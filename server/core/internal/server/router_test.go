package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jarcoal/httpmock"
	accessCore "github.com/oxynote/oxynote/server/core/internal/access"
	githubCore "github.com/oxynote/oxynote/server/core/internal/apps/github"
	slackCore "github.com/oxynote/oxynote/server/core/internal/apps/slack"
	orgCore "github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/github"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/slack"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/metricutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _routeParam matches a chi route parameter.
var _routeParam = regexp.MustCompile(`\{[^}]+\}`)

// The mount a third-party callback lives on is the one thing a handler test
// cannot observe, and getting it wrong is invisible until a delivery is
// dropped in production: /api/x is blocked at the front door, so a webhook
// route mounted there is unreachable by the service that has to call it.
func Test_Server_httpRouter(t *testing.T) {
	t.Parallel()

	s := &Server{
		log: slog.New(slog.DiscardHandler),
		fc:  metricutil.NewFactory("test", prometheus.NewRegistry()),
	}

	// the app handlers read their manager while the routes are being
	// mounted, so they have to exist; unconfigured managers are enough,
	// since only the mount points are under test.
	githubMan, err := githubCore.NewManager(nil, githubCore.Options{})
	require.NoError(t, err)

	slackMan, err := slackCore.NewManager(s.log, nil, nil, nil, nil, slackCore.Options{})
	require.NoError(t, err)

	s.handlers.github = github.NewHandler(s.log, nil, githubMan)
	s.handlers.slack = slack.NewHandler(s.log, nil, nil, slackMan)

	routes := make(map[string]bool)

	require.NoError(t, chi.Walk(
		s.httpRouter(),
		func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			routes[method+" "+route] = true

			return nil
		},
	))

	reachable := []string{
		"POST /api/apps/github/events",
		"GET /api/apps/slack/install",
		"POST /api/apps/slack/events",
		"POST /api/apps/slack/commands",
		"POST /api/apps/slack/slash",
	}

	for _, route := range reachable {
		assert.True(t, routes[route], "%s must be publicly routable", route)
	}

	blocked := []string{
		"POST /api/x/github/events",
		"GET /api/x/slack/install",
		"POST /api/x/slack/events",
		"POST /api/x/slack/commands",
		"POST /api/x/slack/slash",
	}

	for _, route := range blocked {
		assert.False(t, routes[route], "%s sits behind the front door's 403", route)
	}

	// the capability signal lives on the session-authed surface (the "/"
	// mount walks as "*").
	assert.True(t, routes["GET /api/*/capabilities"])

	// MCP is off while its handler is nil, so nothing is mounted for it.
	for route := range routes {
		assert.NotContains(t, route, "/api/mcp")
	}

	// the service-to-service surface stays where it is.
	assert.True(t, routes["POST /api/x/organizations/{organizationId}/teardown"])
	assert.True(t, routes["POST /api/x/organizations/{organizationId}/members/{userId}/leave"])
	assert.True(t, routes["PUT /api/x/documents/{documentId}/branch/{branchId}/"])
	assert.True(t, routes["POST /api/x/email"])

	// the branch operations are reachable only through auth-realtime,
	// which stores the editors' pending changes before core reads the
	// branch and drops the connections a delete leaves behind: a public
	// mount would let a client skip that.
	internalOnly := map[string]string{
		"PUT /api/x/documents/{documentId}/merge":                  "PUT /api/*/documents/{documentId}/merge",
		"POST /api/x/documents/{documentId}/branches":              "POST /api/*/documents/{documentId}/branches/",
		"PUT /api/x/documents/{documentId}/branches/{branchId}":    "PUT /api/*/documents/{documentId}/branches/{branchId}/",
		"DELETE /api/x/documents/{documentId}/branches/{branchId}": "DELETE /api/*/documents/{documentId}/branches/{branchId}/",
	}

	for internal, public := range internalOnly {
		assert.True(t, routes[internal], "%s must be mounted internally", internal)
		assert.False(t, routes[public], "%s must not be publicly routable", public)
	}

	// the branch reads stay public alongside them.
	assert.True(t, routes["GET /api/*/documents/{documentId}/branches/"])
}

// Every route under the session surface names the gate it sits behind.
// A route missing from the table fails the test, so a new route cannot
// ship without a decision. Delete, duplicate and the access rule writes
// check the rest of their access in the handler.
func Test_Server_router(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Gate gate
	}{
		"DELETE /access-groups/{groupId}/":                                       {Gate: _gateOwner},
		"DELETE /data-sources/{dataSourceId}/":                                   {Gate: _gateDataSourceManager},
		"DELETE /documents/{documentId}/":                                        {Gate: _gateDocumentViewer},
		"DELETE /documents/{documentId}/access/rules/":                           {Gate: _gateDocumentViewer},
		"DELETE /documents/{documentId}/branches/{branchId}/reviewers/":          {Gate: _gateDocumentEditor},
		"DELETE /documents/{documentId}/branches/{branchId}/tags/{tagId}":        {Gate: _gateDocumentEditor},
		"DELETE /documents/{documentId}/comments/{commentId}/":                   {Gate: _gateDocumentEditor},
		"DELETE /documents/{documentId}/comments/{commentId}/replies/{replyId}/": {Gate: _gateDocumentEditor},
		"DELETE /documents/{documentId}/hooks/{hookId}/":                         {Gate: _gateDocumentEditor},
		"DELETE /github/":                                                        {Gate: _gateOwner},
		"DELETE /slack/":                                                         {Gate: _gateOwner},
		"DELETE /slack/users/":                                                   {Gate: _gateMember},
		"DELETE /tags/{tagId}":                                                   {Gate: _gateTagManager},
		"DELETE /variables/groups/{groupId}":                                     {Gate: _gateVariableManager},
		"DELETE /variables/{variableId}/":                                        {Gate: _gateVariableManager},
		"DELETE /variables/{variableId}/value":                                   {Gate: _gateMember},
		"GET /access-groups/":                                                    {Gate: _gateMember},
		"GET /access/resources/":                                                 {Gate: _gateMember},
		"GET /ai/chat":                                                           {Gate: _gateMember},
		"GET /capabilities":                                                      {Gate: _gateMember},
		"GET /data-sources/":                                                     {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/":                                      {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/connection":                            {Gate: _gateDataSourceManager},
		"GET /data-sources/{dataSourceId}/logs/":                                 {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/logs/fields/":                          {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/logs/fields/{field}/values":            {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/logs/volume":                           {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/metrics/labels/":                       {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/metrics/labels/{label}/values":         {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/metrics/metadata":                      {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/metrics/series":                        {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/query":                                 {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/sql/metadata":                          {Gate: _gateMember},
		"GET /data-sources/{dataSourceId}/sql/query-labels":                      {Gate: _gateMember},
		"GET /documents/recent":                                                  {Gate: _gateMemberLists},
		"GET /documents/search":                                                  {Gate: _gateMemberLists},
		"GET /documents/search/legacy":                                           {Gate: _gateMemberLists},
		"GET /documents/tree/":                                                   {Gate: _gateMemberLists},
		"GET /documents/{documentId}/access":                                     {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/access/rules/":                              {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/branches/":                                  {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/branches/{branchId}/activity":               {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/branches/{branchId}/reviewers/":             {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/branches/{branchId}/search":                 {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/branches/{branchId}/tags/":                  {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/branches/{branchId}/views":                  {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/comments/":                                  {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/comments/{commentId}/":                      {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/files/{ref}":                                {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/hooks/":                                     {Gate: _gateDocumentViewer},
		"GET /documents/{documentId}/maintainers":                                {Gate: _gateDocumentViewer},
		"GET /github/":                                                           {Gate: _gateMember},
		"GET /github/connect":                                                    {Gate: _gateOwner},
		"GET /github/install":                                                    {Gate: _gateOwner},
		"GET /github/repositories/":                                              {Gate: _gateMember},
		"GET /github/repositories/{repository}/branches":                         {Gate: _gateMember},
		"GET /github/repositories/{repository}/tree":                             {Gate: _gateMember},
		"GET /notifications/":                                                    {Gate: _gateMember},
		"GET /notifications/count":                                               {Gate: _gateMember},
		"GET /organizations/logo/":                                               {Gate: _gateMember},
		"GET /releases/latest":                                                   {Gate: _gateMember},
		"GET /slack/":                                                            {Gate: _gateMember},
		"GET /slack/connect":                                                     {Gate: _gateOwner},
		"GET /slack/install":                                                     {Gate: _gateOwner},
		"GET /slack/messages":                                                    {Gate: _gateMember},
		"GET /slack/users/":                                                      {Gate: _gateMember},
		"GET /slack/users/link":                                                  {Gate: _gateMember},
		"GET /tags/tree/":                                                        {Gate: _gateMemberLists},
		"GET /users/spotlights":                                                  {Gate: _gateMember},
		"GET /users/{userId}/image":                                              {Gate: _gateMember},
		"GET /variables/tree/":                                                   {Gate: _gateMember},
		"POST /access-groups/":                                                   {Gate: _gateOwner},
		"POST /data-sources/":                                                    {Gate: _gateDataSourceManager},
		"POST /documents/":                                                       {Gate: _gateMember},
		"POST /documents/import":                                                 {Gate: _gateMember},
		"POST /documents/{documentId}/branches/{branchId}/blocks/{blockUid}/run": {Gate: _gateDocumentViewer},
		"POST /documents/{documentId}/branches/{branchId}/reviewers/":            {Gate: _gateDocumentEditor},
		"POST /documents/{documentId}/branches/{branchId}/tags/":                 {Gate: _gateDocumentEditor},
		"POST /documents/{documentId}/branches/{branchId}/views":                 {Gate: _gateDocumentViewer},
		"POST /documents/{documentId}/comments/":                                 {Gate: _gateDocumentEditor},
		"POST /documents/{documentId}/comments/{commentId}/replies/":             {Gate: _gateDocumentEditor},
		"POST /documents/{documentId}/duplicate":                                 {Gate: _gateDocumentViewer},
		"POST /documents/{documentId}/files/":                                    {Gate: _gateDocumentEditor},
		"POST /documents/{documentId}/hooks/":                                    {Gate: _gateDocumentEditor},
		"POST /tags/":                                                            {Gate: _gateTagManager},
		"POST /variables/":                                                       {Gate: _gateVariableManager},
		"POST /variables/groups/":                                                {Gate: _gateVariableManager},
		"PUT /access-groups/{groupId}/":                                          {Gate: _gateOwner},
		"PUT /access-groups/{groupId}/members":                                   {Gate: _gateOwner},
		"PUT /access/resources/{resource}":                                       {Gate: _gateOwner},
		"PUT /data-sources/{dataSourceId}/":                                      {Gate: _gateDataSourceManager},
		"PUT /documents/tree/":                                                   {Gate: _gateMember},
		"PUT /documents/{documentId}/access/rules/":                              {Gate: _gateDocumentViewer},
		"PUT /documents/{documentId}/branches/{branchId}/review-approve":         {Gate: _gateDocumentViewer},
		"PUT /documents/{documentId}/comments/{commentId}/":                      {Gate: _gateDocumentEditor},
		"PUT /documents/{documentId}/comments/{commentId}/replies/{replyId}/":    {Gate: _gateDocumentEditor},
		"PUT /documents/{documentId}/comments/{commentId}/status":                {Gate: _gateDocumentEditor},
		"PUT /documents/{documentId}/hooks/{hookId}/":                            {Gate: _gateDocumentEditor},
		"PUT /documents/{documentId}/hooks/{hookId}/reset":                       {Gate: _gateDocumentEditor},
		"PUT /notifications/read-status":                                         {Gate: _gateMember},
		"PUT /organizations/logo/":                                               {Gate: _gateOwner},
		"PUT /slack/users/settings":                                              {Gate: _gateMember},
		"PUT /tags/tree/":                                                        {Gate: _gateTagManager},
		"PUT /tags/{tagId}":                                                      {Gate: _gateTagManager},
		"PUT /tags/{tagId}/visibility":                                           {Gate: _gateMember},
		"PUT /users/image":                                                       {Gate: _gateMember},
		"PUT /users/spotlights":                                                  {Gate: _gateMember},
		"PUT /variables/groups/tree":                                             {Gate: _gateVariableManager},
		"PUT /variables/groups/{groupId}":                                        {Gate: _gateVariableManager},
		"PUT /variables/tree/":                                                   {Gate: _gateVariableManager},
		"PUT /variables/{variableId}/":                                           {Gate: _gateVariableManager},
		"PUT /variables/{variableId}/default":                                    {Gate: _gateVariableManager},
		"PUT /variables/{variableId}/value":                                      {Gate: _gateMember},
	}

	routes := make(map[string]bool)

	require.NoError(t, chi.Walk(
		stubRoleServer(t, stubCallerAccess(stubCaller{Role: orgCore.RoleMember})).router(),
		func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			// the websocket upgrade takes every method and is open to
			// every member. Its topics only read.
			if route != "/ws" {
				routes[method+" "+route] = true
			}

			return nil
		},
	))

	for route := range routes {
		assert.Contains(t, cc, route, "%s names no gate", route)
	}

	for cn := range cc {
		assert.True(t, routes[cn], "%s is not routed", cn)
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assertGate(t, "/api", cn, c.Gate)
		})
	}
}

// The branch operations auth-realtime forwards need an editor on the
// document, the same as every other write.
func Test_Server_internalRouter(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Gate gate
	}{
		"PUT /documents/{documentId}/merge":                  {Gate: _gateDocumentEditor},
		"POST /documents/{documentId}/branches":              {Gate: _gateDocumentEditor},
		"PUT /documents/{documentId}/branches/{branchId}":    {Gate: _gateDocumentEditor},
		"DELETE /documents/{documentId}/branches/{branchId}": {Gate: _gateDocumentEditor},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assertGate(t, "/api/x", cn, c.Gate)
		})
	}
}

// All available gate constants.
const (
	_gateMember            gate = "member"
	_gateMemberLists       gate = "member-lists"
	_gateOwner             gate = "owner"
	_gateTagManager        gate = "tag-manager"
	_gateVariableManager   gate = "variable-manager"
	_gateDataSourceManager gate = "data-source-manager"
	_gateDocumentViewer    gate = "document-viewer"
	_gateDocumentEditor    gate = "document-editor"
)

// gate names the check a route sits behind.
type gate string

// stubCaller describes who sends a request: their organization role,
// their role on every document and whether they manage every resource.
type stubCaller struct {
	Role     orgCore.Role
	Document accessCore.Role
	Manager  bool
}

// assertGate sends the route a request from a caller the gate must
// refuse, then one from a caller it must let through. A route open to
// every member must not look the caller up at all, unless it lists
// documents, which it limits to the ones the caller is shown.
func assertGate(t *testing.T, prefix, route string, g gate) {
	t.Helper()

	method, pattern, found := strings.Cut(route, " ")
	require.True(t, found, "%s names no method", route)

	path := prefix + _routeParam.ReplaceAllStringFunc(pattern, func(string) string {
		return xid.New().String()
	})

	send := func(c stubCaller) (*AccessManagerMock, *httptest.ResponseRecorder) {
		am := stubCallerAccess(c)
		rec := httptest.NewRecorder()

		stubRoleServer(t, am).httpRouter().ServeHTTP(rec, httptest.NewRequest(method, "http://test.com"+path, http.NoBody))

		return am, rec
	}

	refuse := func(c stubCaller, code int, body string) {
		am, rec := send(c)
		assert.Equal(t, code, rec.Code, "%s refuses %+v", route, c)
		assert.JSONEq(t, body, rec.Body.String())
		assert.Equal(t, 1, countCallerLookups(am), "%s looks the caller up once", route)
	}

	pass := func(c stubCaller, refusedCode int, refusedBody string) {
		_, rec := send(c)
		if rec.Code == refusedCode {
			assert.NotEqual(t, refusedBody, strings.TrimSpace(rec.Body.String()), "%s lets %+v through", route, c)
		}
	}

	member := stubCaller{Role: orgCore.RoleMember, Document: accessCore.RoleHidden}
	forbidden := `{"code":"member.forbidden","message":"forbidden"}`
	notFound := `{"code":"general","message":"not found"}`
	notManager := `{"code":"resource_access.forbidden","message":"only owners and managers can change this"}`
	insufficient := `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`

	switch g {
	case _gateMember:
		am, rec := send(member)
		assert.NotEqual(t, http.StatusForbidden, rec.Code, "%s as a member", route)
		assert.Zero(t, countCallerLookups(am), "%s looks the caller up", route)
		assert.Empty(t, am.NewViewerCheckCalls())
	case _gateMemberLists:
		am, rec := send(member)
		assert.NotEqual(t, http.StatusForbidden, rec.Code, "%s as a member", route)
		assert.NotEqual(t, http.StatusNotFound, rec.Code, "%s as a member", route)
		assert.Equal(
			t,
			1,
			len(am.FetchDocumentRolesCalls())+len(am.FetchViewableDocumentsCalls()),
			"%s lists every document",
			route,
		)
	case _gateOwner:
		refuse(member, http.StatusForbidden, forbidden)
		pass(stubCaller{Role: orgCore.RoleOwner}, http.StatusForbidden, forbidden)
	case _gateTagManager, _gateVariableManager, _gateDataSourceManager:
		resource := map[gate]accessCore.Resource{
			_gateTagManager:        accessCore.ResourceTags,
			_gateVariableManager:   accessCore.ResourceVariables,
			_gateDataSourceManager: accessCore.ResourceDataSources,
		}[g]

		am, rec := send(member)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s refuses a member", route)
		assert.JSONEq(t, notManager, rec.Body.String())

		checks := am.AllowsResourceManagingCalls()
		require.Len(t, checks, 1)
		assert.Equal(t, resource, checks[0].Resource)

		pass(stubCaller{Role: orgCore.RoleMember, Manager: true}, http.StatusForbidden, notManager)
	case _gateDocumentViewer:
		refuse(member, http.StatusNotFound, notFound)
		pass(stubCaller{Role: orgCore.RoleMember, Document: accessCore.RoleViewer}, http.StatusNotFound, notFound)
	case _gateDocumentEditor:
		refuse(stubCaller{Role: orgCore.RoleMember, Document: accessCore.RoleViewer}, http.StatusForbidden, insufficient)
		pass(stubCaller{Role: orgCore.RoleMember, Document: accessCore.RoleEditor}, http.StatusForbidden, insufficient)
	default:
		t.Errorf("%s has no gate", route)
	}
}

// stubCallerAccess builds an access manager mock that answers every
// check as the given caller would get it, through the real role rules.
func stubCallerAccess(c stubCaller) *AccessManagerMock {
	caller := accessCore.NewCaller("u1", nil, c.Role)
	documentRole := accessCore.Rules{Everyone: c.Document}.RoleFor(caller)

	return &AccessManagerMock{
		AllowsRoleFunc: func(_ context.Context, _, _ string, least orgCore.Role) error {
			return c.Role.Allows(least)
		},
		AllowsResourceManagingFunc: func(context.Context, string, string, accessCore.Resource) error {
			if c.Role == orgCore.RoleOwner || c.Manager {
				return nil
			}

			return accessCore.ErrForbiddenResource
		},
		FetchDocumentRoleFunc: func(context.Context, string, string, xid.ID) (accessCore.Role, error) {
			return documentRole, nil
		},
	}
}

// countCallerLookups counts the access manager calls that look the
// caller up.
func countCallerLookups(am *AccessManagerMock) int {
	return len(am.AllowsRoleCalls()) +
		len(am.AllowsResourceManagingCalls()) +
		len(am.AllowsDocumentRoleCalls()) +
		len(am.AllowsDocumentMovingCalls()) +
		len(am.AllowsDocumentDeletingCalls()) +
		len(am.CanManageResourceCalls()) +
		len(am.FetchCallerCalls()) +
		len(am.FetchDocumentRoleCalls()) +
		len(am.FetchDocumentRolesCalls()) +
		len(am.FetchDocumentRolesTxCalls()) +
		len(am.FetchViewableDocumentsCalls()) +
		len(am.FilterViewersCalls())
}

// stubRoleServer builds a server whose every session is checked by the
// given access manager mock. Handlers that sit before the role
// check exist, so a request reaches it. The rest stay nil, and a request
// past the check is recovered as a 500.
func stubRoleServer(t *testing.T, am *AccessManagerMock) *Server {
	t.Helper()

	client, mt := testutil.MockHTTP()
	mt.RegisterResponder(
		http.MethodGet,
		"http://auth.test/session",
		httpmock.NewStringResponder(http.StatusOK, `{"session":{"userId":"u1","activeOrganizationId":"org1"}}`),
	)

	s := &Server{
		log:    slog.New(slog.DiscardHandler),
		fc:     metricutil.NewFactory("test", prometheus.NewRegistry()),
		client: client,
		access: am,
		opts: Options{
			Auth: auth.Options{BetterAuthURL: "http://auth.test/session"},
		},
	}

	githubMan, err := githubCore.NewManager(nil, githubCore.Options{})
	require.NoError(t, err)

	slackMan, err := slackCore.NewManager(s.log, nil, nil, nil, nil, slackCore.Options{})
	require.NoError(t, err)

	s.handlers.github = github.NewHandler(s.log, nil, githubMan)
	s.handlers.slack = slack.NewHandler(s.log, nil, nil, slackMan)
	s.handlers.document = document.NewHandler(s.log, &DBMock{}, am, nil, nil, nil, nil, nil, nil, nil, nil, "", "")
	s.handlers.tag = tag.NewHandler(s.log, &DBMock{}, am)

	return s
}
