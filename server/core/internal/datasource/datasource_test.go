package datasource

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/datasource/demo"
	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/cryptoutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// undecryptableCredentials returns credentials in the state a failed decrypt
// leaves behind, which is the only way they reach it.
func undecryptableCredentials(t *testing.T) credentials.Credentials {
	t.Helper()

	keys, err := cryptoutil.ParseKeyring(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	require.NoError(t, err)

	creds := stubCredentials("ciphertext")
	require.Error(t, creds.Decrypt(keys, nil))

	return creds
}

func Test_Type_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Type Type
		Err  error
	}{
		"Empty":             {Err: ErrInvalidType},
		"Unknown":           {Type: "graphite", Err: ErrInvalidType},
		"Padded upper case": {Type: " PROMETHEUS ", Err: ErrInvalidType},
		"Prometheus":        {Type: TypePrometheus},
		"PostgreSQL":        {Type: TypePostgreSQL},
		"Supabase":          {Type: TypeSupabase},
		"MariaDB":           {Type: TypeMariaDB},
		"MySQL":             {Type: TypeMySQL},
		"Loki":              {Type: TypeLoki},
		"VictoriaLogs":      {Type: TypeVictoriaLogs},
		"VictoriaMetrics":   {Type: TypeVictoriaMetrics},
		"OpenSearch":        {Type: TypeOpenSearch},
		"Elasticsearch":     {Type: TypeElasticsearch},
		"Tempo":             {Type: TypeTempo},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Type.Validate())
		})
	}
}

func Test_Type_credentialsKinds(t *testing.T) {
	cc := map[string]struct {
		Type   Type
		Result []credentials.Kind
	}{
		"Unknown type": {
			Type: "graphite",
		},
		"Prometheus": {
			Type:   TypePrometheus,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"Loki": {
			Type:   TypeLoki,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"VictoriaLogs": {
			Type:   TypeVictoriaLogs,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"VictoriaMetrics": {
			Type:   TypeVictoriaMetrics,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"OpenSearch": {
			Type:   TypeOpenSearch,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"Elasticsearch": {
			Type:   TypeElasticsearch,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"Tempo": {
			Type:   TypeTempo,
			Result: []credentials.Kind{credentials.KindBasic, credentials.KindToken},
		},
		"PostgreSQL": {
			Type:   TypePostgreSQL,
			Result: []credentials.Kind{credentials.KindBasic},
		},
		"Supabase": {
			Type:   TypeSupabase,
			Result: []credentials.Kind{credentials.KindBasic},
		},
		"MariaDB": {
			Type:   TypeMariaDB,
			Result: []credentials.Kind{credentials.KindBasic},
		},
		"MySQL": {
			Type:   TypeMySQL,
			Result: []credentials.Kind{credentials.KindBasic},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Type.credentialsKinds())
		})
	}
}

func Test_Type_QueryStrings(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Type   Type
		Query  string
		Result string
		Err    error
	}{
		"Unknown type":    {Type: "graphite", Query: "$v", Result: `a'b"c`},
		"PostgreSQL":      {Type: TypePostgreSQL, Query: "$v", Result: `a'b"c`},
		"Supabase":        {Type: TypeSupabase, Query: "$v", Result: `a'b"c`},
		"MariaDB":         {Type: TypeMariaDB, Query: "$v", Result: `a'b"c`},
		"MySQL":           {Type: TypeMySQL, Query: "$v", Result: `a'b"c`},
		"Prometheus":      {Type: TypePrometheus, Query: `'$v'`, Result: `'a\'b"c'`},
		"VictoriaMetrics": {Type: TypeVictoriaMetrics, Query: `'$v'`, Result: `'a\'b"c'`},
		// single quotes open a string in PromQL, but not in LogQL.
		"Loki":                  {Type: TypeLoki, Query: `"$v"`, Result: `"a'b\"c"`},
		"Loki without a string": {Type: TypeLoki, Query: `'$v'`, Err: assert.AnError},
		"VictoriaLogs":          {Type: TypeVictoriaLogs, Query: `"$v"`, Result: `"a'b\"c"`},
		"OpenSearch":            {Type: TypeOpenSearch, Query: "$v", Result: `a'b\"c`},
		"Elasticsearch":         {Type: TypeElasticsearch, Query: "$v", Result: `a'b\"c`},
		// # starts a comment in LogQL, but not in TraceQL.
		"Tempo": {Type: TypeTempo, Query: "{ .a#b=`$v` }", Result: "{ .a#b=`a'b\"c` }"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variable.Substitute(map[string]string{"v": `a'b"c`}, c.Type.QueryStrings(), c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, []string{c.Result}, res)
		})
	}
}

func Test_Type_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := TypePrometheus.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "prometheus", string(text))
}

func Test_Type_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text string
		Type Type
	}{
		"Known":                     {Text: "prometheus", Type: TypePrometheus},
		"Padded upper case":         {Text: " PROMETHEUS ", Type: TypePrometheus},
		"Unknown":                   {Text: "graphite", Type: "graphite"},
		"Padded upper case unknown": {Text: " Graphite ", Type: "graphite"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var ty Type

			require.NoError(t, ty.UnmarshalText([]byte(c.Text)))
			assert.Equal(t, c.Type, ty)
		})
	}
}

func Test_NewDataSource(t *testing.T) {
	t.Parallel()

	creds := stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`)

	cc := map[string]struct {
		Input  CreateInput
		Result *DataSource
		Err    error
	}{
		"Name of white space only": {
			Input: CreateInput{Type: TypePrometheus, Name: "   "},
			Err:   ErrInvalidName,
		},
		"Invalid credentials": {
			Input: CreateInput{Type: TypePrometheus, Name: "test-source", URL: "http://prometheus.test", Credentials: stubCredentials(`[1]`)},
			Err:   credentials.ErrInvalid,
		},
		"URL of white space only": {
			Input: CreateInput{Type: TypePrometheus, Name: "test-source", URL: " \t\n "},
			Err:   ErrInvalidURL,
		},
		"URL that does not parse": {
			Input: CreateInput{Type: TypePrometheus, Name: "test-source", URL: "http://prometheus.test/%"},
			Err:   ErrInvalidURL,
		},
		"Settings without a required key": {
			Input: CreateInput{Type: TypeOpenSearch, Name: "test-source", URL: "http://opensearch.test"},
			Err:   ErrInvalidSettings,
		},
		"Successful creation with settings": {
			Input: CreateInput{
				Type:     TypeOpenSearch,
				Name:     "test-source",
				URL:      "http://opensearch.test",
				Settings: Settings(`{"index":" logs-* "}`),
			},
			Result: &DataSource{
				OrganizationID: "org-1",
				Name:           "test-source",
				Type:           TypeOpenSearch,
				URL:            "http://opensearch.test",
				Settings:       Settings(`{"index":" logs-* "}`),
				Status:         processor.ConnectionStatusSuccess,
			},
		},
		"Successful creation": {
			Input: CreateInput{
				Type:        TypePrometheus,
				Name:        " test-source ",
				URL:         " http://prometheus.test\n",
				Credentials: creds,
			},
			Result: &DataSource{
				OrganizationID: "org-1",
				Name:           "test-source",
				Type:           TypePrometheus,
				URL:            "http://prometheus.test",
				Credentials:    creds,
				Status:         processor.ConnectionStatusSuccess,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewDataSource(c.Input, "org-1")

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Nil(t, res)
				return
			}

			require.NotNil(t, res)
			assert.False(t, res.ID.IsNil())
			assert.WithinDuration(t, timeutil.Now(), res.CreatedAt, time.Second)
			testutil.AssertFilterEqual(t, c.Result, res, xid.ID{}, time.Time{})
		})
	}
}

func Test_NewDemoDataSources(t *testing.T) {
	t.Parallel()

	dd, err := NewDemoDataSources("org-1")
	require.NoError(t, err)
	require.Len(t, dd, 3)

	for i, exp := range []struct {
		Name string
		Type Type
	}{
		{Name: "Demo Metrics", Type: TypePrometheus},
		{Name: "Demo Logs", Type: TypeLoki},
		{Name: "Demo Traces", Type: TypeTempo},
	} {
		ds := dd[i]
		assert.False(t, ds.ID.IsNil())
		assert.Equal(t, "org-1", ds.OrganizationID)
		assert.Equal(t, exp.Name, ds.Name)
		assert.Equal(t, exp.Type, ds.Type)
		assert.Equal(t, demo.URL, ds.URL)
		assert.Equal(t, credentials.Credentials{}, ds.Credentials)
	}

	assert.NotEqual(t, dd[0].ID, dd[1].ID)
}

func Test_DataSource_Info(t *testing.T) {
	t.Parallel()

	id := xid.New()

	ds := &DataSource{
		ID:   id,
		Name: "test-source",
		Type: TypePostgreSQL,
	}

	assert.Equal(t, Info{
		ID:   id,
		Name: "test-source",
		Type: TypePostgreSQL,
	}, ds.Info())
}

func Test_CreateInput_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input CreateInput
		Err   error
	}{
		// the name and credentials are invalid too, so only a type checked
		// first gives this error.
		"Unknown type": {
			Input: CreateInput{Type: "graphite", Credentials: stubCredentials(`[1]`)},
			Err:   ErrInvalidType,
		},
		"Empty name": {
			Input: CreateInput{Type: TypePrometheus},
			Err:   ErrInvalidName,
		},
		"Name of white space only": {
			Input: CreateInput{Type: TypePrometheus, Name: " \t\n "},
			Err:   ErrInvalidName,
		},
		"Name over the length limit": {
			Input: CreateInput{Type: TypePrometheus, Name: strings.Repeat("é", _maxNameLength+1)},
			Err:   ErrNameTooLong,
		},
		"Empty URL": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics"},
			Err:   ErrInvalidURL,
		},
		"URL of white space only": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: " \t\n "},
			Err:   ErrInvalidURL,
		},
		"URL that does not parse": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://prometheus:9090/%"},
			Err:   ErrInvalidURL,
		},
		"Credentials that are not an object": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test", Credentials: stubCredentials(`[1]`)},
			Err:   credentials.ErrInvalid,
		},
		"Credentials holding a number": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test", Credentials: stubCredentials(`{"username":1,"kind":"basic"}`)},
			Err:   credentials.ErrInvalid,
		},
		"Credentials without a kind": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test", Credentials: stubCredentials(`{"username":"user"}`)},
			Err:   credentials.ErrInvalid,
		},
		"Token credentials for a SQL type": {
			Input: CreateInput{Type: TypePostgreSQL, Name: "DB", URL: "postgres://db.test:5432/oxynote", Credentials: stubCredentials(`{"token":"secret","kind":"token"}`)},
			Err:   credentials.ErrInvalid,
		},
		"Token credentials for Loki": {
			Input: CreateInput{Type: TypeLoki, Name: "Logs", URL: "http://loki.test", Credentials: stubCredentials(`{"token":"secret","kind":"token"}`)},
		},
		"Token credentials for VictoriaMetrics": {
			Input: CreateInput{Type: TypeVictoriaMetrics, Name: "Metrics", URL: "http://victoriametrics.test", Credentials: stubCredentials(`{"token":"secret","kind":"token"}`)},
		},
		"Token credentials for VictoriaLogs": {
			Input: CreateInput{Type: TypeVictoriaLogs, Name: "Logs", URL: "http://victorialogs.test", Credentials: stubCredentials(`{"token":"secret","kind":"token"}`)},
		},
		"No credentials": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test"},
		},
		"Name at the limit once trimmed": {
			Input: CreateInput{Type: TypePrometheus, Name: " " + strings.Repeat("é", _maxNameLength) + " ", URL: "http://source.test"},
		},
		"Valid credentials": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test", Credentials: stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`)},
		},
		"URL with outer white space": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: " http://source.test\n"},
		},
		"Demo URL": {
			Input: CreateInput{Type: TypePrometheus, Name: "Demo", URL: demo.URL},
		},
		"PostgreSQL URL": {
			Input: CreateInput{Type: TypePostgreSQL, Name: "DB", URL: "postgres://user:pass@db.test:5432/oxynote?sslmode=disable"}, //nolint:gosec // static test credentials
		},
		"MySQL URL": {
			Input: CreateInput{Type: TypeMySQL, Name: "DB", URL: "mysql://user:pass@db.test:3306/oxynote"}, //nolint:gosec // static test credentials
		},
		"Settings the type does not take": {
			Input: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test", Settings: Settings(`{"index":"logs-*"}`)},
			Err:   ErrInvalidSettings,
		},
		"Setting of white space only": {
			Input: CreateInput{Type: TypeOpenSearch, Name: "Logs", URL: "http://opensearch.test", Settings: Settings(`{"index":" "}`)},
			Err:   ErrInvalidSettings,
		},
		"OpenSearch settings": {
			Input: CreateInput{Type: TypeOpenSearch, Name: "Logs", URL: "http://opensearch.test", Settings: Settings(`{"index":"logs-*","timeField":"ts"}`)},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_CreateInput_sanitize(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  CreateInput
		Result CreateInput
	}{
		"Name without outer white space": {
			Input:  CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test"},
			Result: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test"},
		},
		"Name with outer white space": {
			Input:  CreateInput{Type: TypePrometheus, Name: " \tMetrics\n ", URL: "http://source.test"},
			Result: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test"},
		},
		"URL with outer white space": {
			Input:  CreateInput{Type: TypePrometheus, Name: "Metrics", URL: " \thttp://source.test\n "},
			Result: CreateInput{Type: TypePrometheus, Name: "Metrics", URL: "http://source.test"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Input.sanitize())
		})
	}
}

func Test_DataSource_ApplyUpdate(t *testing.T) {
	cc := map[string]struct {
		DataSource *DataSource
		Inp        UpdateInput
		Name       string
		URL        string
		Settings   Settings
		Creds      credentials.Credentials
		Err        error
	}{
		"Name of white space only": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				Name: null.StringFrom("   "),
			},
			Err: ErrInvalidName,
		},
		"URL of white space only": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				URL: null.StringFrom("   "),
			},
			Err: ErrInvalidURL,
		},
		"URL that does not parse": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				URL: null.StringFrom("http://old.test/%"),
			},
			Err: ErrInvalidURL,
		},
		"Error returned by updatedCredentials": {
			DataSource: &DataSource{
				Type: Type("bogus"),
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				Credentials: null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			},
			Err: assert.AnError,
		},
		"Settings the type does not take": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				Settings: null.ValueFrom(Settings(`{"index":"logs-*"}`)),
			},
			Err: ErrInvalidSettings,
		},
		"Successful update of settings": {
			DataSource: &DataSource{
				Type:     TypeOpenSearch,
				Name:     "old",
				URL:      "http://old.test",
				Settings: Settings(`{"index":"old-*","timeField":"ts"}`),
			},
			Inp: UpdateInput{
				Settings: null.ValueFrom(Settings(`{"index":" new-* "}`)),
			},
			Name:     "old",
			URL:      "http://old.test",
			Settings: Settings(`{"index":" new-* "}`),
		},
		"Successful update without any fields set": {
			DataSource: &DataSource{
				Type:     TypeOpenSearch,
				Name:     "old",
				URL:      "http://old.test",
				Settings: Settings(`{"index":"logs-*"}`),
			},
			Name:     "old",
			URL:      "http://old.test",
			Settings: Settings(`{"index":"logs-*"}`),
		},
		"Successful update of name and url": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				Name: null.StringFrom(" new "),
				URL:  null.StringFrom("http://new.test"),
			},
			Name: "new",
			URL:  "http://new.test",
		},
		"Successful update of a padded url": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				URL: null.StringFrom(" http://new.test\n"),
			},
			Name: "old",
			URL:  "http://new.test",
		},
		// the stored credentials were entered for the old endpoint.
		"Changed url clears credentials": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Name:        "old",
				URL:         "http://old.test",
				Credentials: stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`),
			},
			Inp: UpdateInput{
				URL: null.StringFrom("http://new.test"),
			},
			Name: "old",
			URL:  "http://new.test",
		},
		"Changed url keeps only the credentials sent with it": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Name:        "old",
				URL:         "http://old.test",
				Credentials: stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`),
			},
			Inp: UpdateInput{
				URL:         null.StringFrom("http://new.test"),
				Credentials: null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","password":"new"}`)),
			},
			Name:  "old",
			URL:   "http://new.test",
			Creds: stubCredentials(`{"username":"","password":"new","kind":"basic"}`),
		},
		"Unchanged url keeps credentials": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Name:        "old",
				URL:         "http://old.test",
				Credentials: stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`),
			},
			Inp: UpdateInput{
				URL: null.StringFrom("http://old.test"),
			},
			Name:  "old",
			URL:   "http://old.test",
			Creds: stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`),
		},
		"Successful update of credentials": {
			DataSource: &DataSource{
				Type: TypePrometheus,
				Name: "old",
				URL:  "http://old.test",
			},
			Inp: UpdateInput{
				Credentials: null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			},
			Name:  "old",
			URL:   "http://old.test",
			Creds: stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Successful update of undecryptable credentials": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Name:        "old",
				URL:         "http://old.test",
				Credentials: undecryptableCredentials(t),
			},
			Inp: UpdateInput{
				Credentials: null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user","password":"pass"}`)),
			},
			Name:  "old",
			URL:   "http://old.test",
			Creds: stubCredentials(`{"username":"user","password":"pass","kind":"basic"}`),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := c.DataSource.ApplyUpdate(c.Inp)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Name, res.Name)
			assert.Equal(t, c.URL, res.URL)
			assert.Equal(t, c.Settings, res.Settings)
			assert.Equal(t, c.Creds, res.Credentials)
			require.True(t, res.UpdatedAt.Valid)
			assert.WithinDuration(t, timeutil.Now(), res.UpdatedAt.Time, time.Second)
			assert.Equal(t, "old", c.DataSource.Name)
			assert.False(t, c.DataSource.UpdatedAt.Valid)
		})
	}
}

func Test_DataSource_updatedCredentials(t *testing.T) {
	cc := map[string]struct {
		DataSource *DataSource
		Inp        null.Value[credentials.UpdateInput]
		Creds      credentials.Credentials
		Err        error
	}{
		"Skipped update without valid input": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Credentials: stubCredentials(`{"username":"old","password":"","kind":"basic"}`),
			},
			Creds: stubCredentials(`{"username":"old","password":"","kind":"basic"}`),
		},
		"Error returned by processor.UpdateCredentials for prometheus": {
			DataSource: &DataSource{Type: TypePrometheus},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{`)),
			Err:        assert.AnError,
		},
		"Successful prometheus update": {
			DataSource: &DataSource{Type: TypePrometheus},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Error returned by processor.UpdateCredentials for postgresql": {
			DataSource: &DataSource{Type: TypePostgreSQL},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{`)),
			Err:        assert.AnError,
		},
		"Successful postgresql update": {
			DataSource: &DataSource{Type: TypePostgreSQL},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Successful supabase update": {
			DataSource: &DataSource{Type: TypeSupabase},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Error returned by processor.UpdateCredentials for mariadb": {
			DataSource: &DataSource{Type: TypeMariaDB},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{`)),
			Err:        assert.AnError,
		},
		"Successful mariadb update": {
			DataSource: &DataSource{Type: TypeMariaDB},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Successful mysql update": {
			DataSource: &DataSource{Type: TypeMySQL},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Successful loki update": {
			DataSource: &DataSource{Type: TypeLoki},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Update without a kind and nothing stored": {
			DataSource: &DataSource{Type: TypeLoki},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"username":"user"}`)),
			Err:        credentials.ErrInvalidKind,
		},
		"Token refused for mysql": {
			DataSource: &DataSource{Type: TypeMySQL},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"token","token":"secret"}`)),
			Err:        credentials.ErrInvalid,
		},
		"Successful loki token update": {
			DataSource: &DataSource{Type: TypeLoki},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"token","token":"secret"}`)),
			Creds:      stubCredentials(`{"token":"secret","kind":"token"}`),
		},
		"Successful victorialogs basic update": {
			DataSource: &DataSource{Type: TypeVictoriaLogs},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds:      stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
		"Successful prometheus switch to a token": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Credentials: stubCredentials(`{"caCertificate":"pem","username":"user","password":"pass","kind":"basic"}`),
			},
			Inp:   null.ValueFrom(credentials.UpdateInput(`{"kind":"token","token":"secret"}`)),
			Creds: stubCredentials(`{"caCertificate":"pem","token":"secret","kind":"token"}`),
		},
		"Invalid data source type": {
			DataSource: &DataSource{Type: Type("bogus")},
			Inp:        null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Err:        assert.AnError,
		},
		"Skipped update leaves undecryptable credentials as they are": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Credentials: undecryptableCredentials(t),
			},
			Creds: undecryptableCredentials(t),
		},
		"Successful update replaces undecryptable credentials wholesale": {
			DataSource: &DataSource{
				Type:        TypePrometheus,
				Credentials: undecryptableCredentials(t),
			},
			Inp:   null.ValueFrom(credentials.UpdateInput(`{"kind":"basic","username":"user"}`)),
			Creds: stubCredentials(`{"username":"user","password":"","kind":"basic"}`),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := c.DataSource.updatedCredentials(c.Inp)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Creds, res)
		})
	}
}

func Test_UpdateInput_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input UpdateInput
		Err   error
	}{
		"Name of white space only": {
			Input: UpdateInput{Name: null.StringFrom("   ")},
			Err:   ErrInvalidName,
		},
		"Name over the length limit": {
			Input: UpdateInput{Name: null.StringFrom(strings.Repeat("a", _maxNameLength+1))},
			Err:   ErrNameTooLong,
		},
		"Empty URL": {
			Input: UpdateInput{URL: null.StringFrom("")},
			Err:   ErrInvalidURL,
		},
		"URL of white space only": {
			Input: UpdateInput{URL: null.StringFrom(" \t\n ")},
			Err:   ErrInvalidURL,
		},
		"URL that does not parse": {
			Input: UpdateInput{URL: null.StringFrom("http://prometheus:9090/%")},
			Err:   ErrInvalidURL,
		},
		"Name unset": {
			Input: UpdateInput{URL: null.StringFrom("http://new.test")},
		},
		"URL unset": {
			Input: UpdateInput{Name: null.StringFrom("Metrics")},
		},
		"Name with outer white space": {
			Input: UpdateInput{Name: null.StringFrom(" Metrics ")},
		},
		"URL with outer white space": {
			Input: UpdateInput{URL: null.StringFrom(" http://new.test ")},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_UpdateInput_sanitize(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  UpdateInput
		Result UpdateInput
	}{
		"Name unset": {
			Input:  UpdateInput{URL: null.StringFrom("http://new.test")},
			Result: UpdateInput{URL: null.StringFrom("http://new.test")},
		},
		"Name with outer white space": {
			Input:  UpdateInput{Name: null.StringFrom(" Metrics\t")},
			Result: UpdateInput{Name: null.StringFrom("Metrics")},
		},
		"URL with outer white space": {
			Input:  UpdateInput{URL: null.StringFrom(" http://new.test\n")},
			Result: UpdateInput{URL: null.StringFrom("http://new.test")},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Input.sanitize())
		})
	}
}

func Test_validateName(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Name string
		Err  error
	}{
		"Empty name": {
			Err: ErrInvalidName,
		},
		"Name over the length limit": {
			Name: strings.Repeat("a", _maxNameLength+1),
			Err:  ErrNameTooLong,
		},
		"Name at the length limit": {
			Name: strings.Repeat("a", _maxNameLength),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, validateName(c.Name))
		})
	}
}

// stubCredentials returns credentials holding the given JSON.
func stubCredentials(data string) credentials.Credentials {
	var creds credentials.Credentials
	if err := creds.UnmarshalJSON([]byte(data)); err != nil {
		panic("cannot set test credentials: " + err.Error())
	}

	return creds
}
