// Package processor implements the per-type data-source clients used for connection tests and queries.
package processor

import (
	"cmp"
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
)

const (
	// _mysqlConnMaxLifetime bounds how long a MySQL connection may be
	// reused.
	_mysqlConnMaxLifetime = 30 * time.Second

	// _mysqlConnectTimeout bounds the initial MySQL dial.
	_mysqlConnectTimeout = 10 * time.Second

	// _mysqlMaxConns caps the connections one data source's pool holds.
	_mysqlMaxConns = 10
)

// _mysqlReadOnlyPrivileges is the set of MySQL/MariaDB privileges considered read-only.
var _mysqlReadOnlyPrivileges = map[string]struct{}{
	"SELECT":             {},
	"SHOW VIEW":          {},
	"SHOW DATABASES":     {},
	"PROCESS":            {},
	"REPLICATION CLIENT": {},
	"REPLICATION SLAVE":  {},
	"USAGE":              {},
}

// _mysqlAuthErrors are the driver error numbers that mean the server refused
// the credentials rather than failing to answer.
var _mysqlAuthErrors = map[uint16]bool{
	1044: true, // access denied for user to database.
	1045: true, // access denied for user.
	1698: true, // access denied, authentication plugin refused.
}

// _sqlNumericTypes are the column types whose values carry a magnitude
// rather than a name. DECIMAL is the one that matters most: the driver
// returns it as bytes, so nothing about the value says it is a number.
var _sqlNumericTypes = map[string]bool{
	"TINYINT":            true,
	"SMALLINT":           true,
	"MEDIUMINT":          true,
	"INT":                true,
	"INTEGER":            true,
	"BIGINT":             true,
	"UNSIGNED TINYINT":   true,
	"UNSIGNED SMALLINT":  true,
	"UNSIGNED MEDIUMINT": true,
	"UNSIGNED INT":       true,
	"UNSIGNED BIGINT":    true,
	"DECIMAL":            true,
	"NUMERIC":            true,
	"FLOAT":              true,
	"DOUBLE":             true,
	"REAL":               true,
	"BIT":                true,
}

// _mysqlColumnList matches the parenthesized column list of a column-level
// grant.
var _mysqlColumnList = regexp.MustCompile(`\([^()]*\)`)

// MySQL represents a MySQL data source processor. It keeps a pool of
// connections to the data source until it is closed.
type MySQL struct {
	inp Input

	mu     sync.Mutex
	db     *sql.DB
	closed bool
}

// NewMySQL creates a new MySQL data source processor.
func NewMySQL(inp Input) *MySQL {
	return &MySQL{
		inp: inp,
	}
}

// Close closes the pool, waiting for the queries it is running.
func (m *MySQL) Close() error {
	m.mu.Lock()
	db := m.db
	m.closed = true
	m.mu.Unlock()

	if db == nil {
		return nil
	}

	return db.Close()
}

// TestConnection tests the connection to the MySQL data source. The data
// source passes only when its account holds read-only grants: queries run on
// sessions nothing else makes read-only, so the grants are what keep them
// from writing.
func (m *MySQL) TestConnection(ctx context.Context) (ConnectionStatus, error) {
	db, err := m.connect()
	if err != nil {
		return mysqlConnectionStatus(err), nil
	}

	if err = db.PingContext(ctx); err != nil {
		return mysqlConnectionStatus(err), nil
	}

	readOnly, err := mysqlCheckReadOnly(ctx, db)
	if err != nil {
		return mysqlConnectionStatus(err), nil
	}

	if !readOnly {
		return ConnectionStatusNotReadOnly, nil
	}

	return ConnectionStatusSuccess, nil
}

// mysqlConnectionStatus classifies a failed connection attempt. A refused
// handshake is reported as unauthorized rather than unreachable: the two are
// indistinguishable to the user otherwise, and a typo in the password is the
// far more common of them.
func mysqlConnectionStatus(err error) ConnectionStatus {
	if errors.Is(err, credentials.ErrInvalidCACertificate) {
		return ConnectionStatusInvalidCACertificate
	}

	if mysqlErr, ok := errors.AsType[*mysql.MySQLError](err); ok && _mysqlAuthErrors[mysqlErr.Number] {
		return ConnectionStatusUnauthorized
	}

	return ConnectionStatusUnreachable
}

// Metadata retrieves all tables and their columns from the MySQL data source.
func (m *MySQL) Metadata(ctx context.Context) (*SQLMetadataResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	db, err := m.connect()
	if err != nil {
		return nil, fmt.Errorf("error connecting to mysql: %w", err)
	}

	rows, err := db.QueryContext(ctx, //nolint:rowserrcheck // scanInformationSchema checks rows.Err
		"SELECT table_schema, table_name, column_name FROM information_schema.columns WHERE table_schema NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys') ORDER BY table_schema, table_name, ordinal_position",
	)
	if err != nil {
		return nil, fmt.Errorf("error fetching metadata: %w", err)
	}
	defer rows.Close() //nolint:errcheck // error provides no meaningful info

	tables, err := scanInformationSchema(rows)
	if err != nil {
		return nil, err
	}

	var defaultSchema string

	err = db.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&defaultSchema)
	if err != nil {
		return nil, fmt.Errorf("error fetching default schema: %w", err)
	}

	return &SQLMetadataResult{
		Tables:        tables,
		DefaultSchema: defaultSchema,
	}, nil
}

// QueryLabels executes a SQL query with LIMIT 1 against the MySQL data source,
// with its macros and the variables in vars expanded, and returns the string (label) columns with their example values.
func (m *MySQL) QueryLabels(ctx context.Context, q string, tr TimeRange, vars map[string]string) (map[string]string, error) {
	q, _, err := expandSQL(q, _mySQLDialect, tr, vars)
	if err != nil {
		return nil, err
	}

	q = sqlSetLimit(q, 1)

	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	db, err := m.connect()
	if err != nil {
		return nil, fmt.Errorf("error connecting to mysql: %w", err)
	}

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, mysqlQueryError(err)
	}
	defer rows.Close() //nolint:errcheck // error provides no meaningful info

	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("error reading columns: %w", err)
	}

	labels := make(map[string]string)

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, mysqlQueryError(err)
		}

		return labels, nil
	}

	dest := make([]any, len(columns))
	ptrs := make([]any, len(columns))

	for i := range dest {
		ptrs[i] = &dest[i]
	}

	if err := rows.Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("error scanning row: %w", err)
	}

	for i, v := range dest {
		switch s := v.(type) {
		case []byte:
			labels[columns[i]] = string(s)
		case string:
			labels[columns[i]] = s
		default:
		}
	}

	return labels, nil
}

// Query executes a SQL query against the MySQL data source, with its
// macros and the variables in vars expanded.
func (m *MySQL) Query(ctx context.Context, q string, tr TimeRange, vars map[string]string) (*MySQLQueryResult, error) {
	q, fill, err := expandSQL(q, _mySQLDialect, tr, vars)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	db, err := m.connect()
	if err != nil {
		return nil, fmt.Errorf("error connecting to mysql: %w", err)
	}

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, mysqlQueryError(err)
	}
	defer rows.Close() //nolint:errcheck // error provides no meaningful info

	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("error reading columns: %w", err)
	}

	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, fmt.Errorf("error reading column types: %w", err)
	}

	columnTypes := make([]string, len(types))
	for i, ct := range types {
		columnTypes[i] = ct.DatabaseTypeName()
	}

	var (
		resultRows  [][]any
		payloadSize int
	)

	for rows.Next() {
		dest := make([]any, len(columns))
		ptrs := make([]any, len(columns))

		for i := range dest {
			ptrs[i] = &dest[i]
		}

		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("error scanning row: %w", err)
		}

		for i, v := range dest {
			payloadSize += estimateValueSize(v)
			dest[i] = mysqlNormalizeValue(v, columnTypes[i])
		}

		if payloadSize > _queryPayloadLimit {
			return nil, NewInvalidQueryError("query result exceeds the maximum payload size")
		}

		resultRows = append(resultRows, dest)
	}

	if err := rows.Err(); err != nil {
		return nil, mysqlQueryError(err)
	}

	return &MySQLQueryResult{
		Columns:     columns,
		ColumnTypes: columnTypes,
		Rows:        resultRows,
		Fill:        fill,
	}, nil
}

// connect returns the pool of connections to the data source, opening it
// on first use.
func (m *MySQL) connect() (*sql.DB, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return nil, _errClosed
	}

	if m.db != nil {
		return m.db, nil
	}

	cfg, err := m.buildConfig()
	if err != nil {
		return nil, err
	}

	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, fmt.Errorf("error connecting to mysql: %w", err)
	}

	db := sql.OpenDB(connector)

	db.SetMaxOpenConns(_mysqlMaxConns)
	db.SetMaxIdleConns(_mysqlMaxConns)
	db.SetConnMaxLifetime(_mysqlConnMaxLifetime)

	m.db = db

	return db, nil
}

// buildConfig builds the MySQL driver configuration from the URL and
// credentials. The URL has the form mysql://user:pass@host:3306/db.
func (m *MySQL) buildConfig() (*mysql.Config, error) {
	u, err := url.Parse(m.inp.URL())
	if err != nil {
		return nil, fmt.Errorf("error parsing mysql url: %w", err)
	}

	var (
		username string
		password string
	)

	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
	}

	rawCreds := m.inp.Credentials()

	creds, err := rawCreds.Basic()
	if err != nil {
		return nil, err
	}

	// each typed credential replaces only its own part of the URL, so a
	// password typed for a user written in the URL keeps that user.
	username = cmp.Or(creds.Username, username)
	password = cmp.Or(creds.Password, password)

	host := u.Hostname()
	port := u.Port()

	if port == "" {
		port = "3306"
	}

	dbName := strings.TrimPrefix(u.Path, "/")

	cfg := mysql.NewConfig()
	cfg.User = username
	cfg.Passwd = password
	cfg.Net = "tcp"
	cfg.Addr = host + ":" + port
	cfg.DBName = dbName
	cfg.ParseTime = true
	cfg.Timeout = _mysqlConnectTimeout

	// a CA certificate replaces whatever TLS the URL asks for, which could
	// skip the certificate the CA is there to check. The driver checks it
	// against the host.
	if creds.HasCACertificate() {
		roots, rerr := creds.RootCAs()
		if rerr != nil {
			return nil, rerr
		}

		cfg.TLS = &tls.Config{
			RootCAs:    roots,
			MinVersion: tls.VersionTLS12,
		}

		return cfg, nil
	}

	// carry the recognised connection parameters over from the URL; without
	// this a data source cannot ask for TLS and credentials cross the wire in
	// the clear.
	if mode := u.Query().Get("tls"); mode != "" {
		cfg.TLSConfig = mode
	}

	return cfg, nil
}

// MySQLQueryResult represents the result of a MySQL query.
type MySQLQueryResult struct {
	// Columns contains the column names of the result set.
	Columns []string `json:"columns"`

	// Rows contains the result rows, each as a slice of values.
	Rows [][]any `json:"rows"`

	// ColumnTypes contains the database type of each column, which is what
	// separates a numeric column from a label: the driver hands DECIMAL
	// over as bytes, exactly like a VARCHAR, so the value alone cannot
	// tell them apart. It is encoded so a cached result still classifies
	// its columns.
	ColumnTypes []string `json:"columnTypes"`

	// Fill specifies the fill mode of the query's group macro, or nil when
	// it has none. It is encoded so a cached result still fills.
	Fill *sqlFill `json:"fill,omitempty"`
}

// HasData reports whether the result holds any row.
func (mqr *MySQLQueryResult) HasData() bool {
	return mqr != nil && len(mqr.Rows) > 0
}

// sql returns the dialect-agnostic view of the result, which is where the
// transformation into series lives.
func (mqr *MySQLQueryResult) sql() sqlQueryResult {
	return sqlQueryResult{
		Columns:     mqr.Columns,
		Rows:        mqr.Rows,
		ColumnTypes: mqr.ColumnTypes,
		Fill:        mqr.Fill,
	}
}

// Transform transforms a MySQLQueryResult into a unified QueryResult
// based on the requested chart type.
func (mqr *MySQLQueryResult) Transform(ct ChartType) (*QueryResult, error) {
	return mqr.sql().transform(ct, mysqlParseTimestamp, mysqlParseNumericValue)
}

// mysqlCheckReadOnly checks whether the connected user has only read-only privileges
// by parsing the output of SHOW GRANTS FOR CURRENT_USER().
func mysqlCheckReadOnly(ctx context.Context, db *sql.DB) (bool, error) {
	rows, err := db.QueryContext(ctx, "SHOW GRANTS FOR CURRENT_USER()")
	if err != nil {
		return false, err
	}
	defer rows.Close() //nolint:errcheck // error provides no meaningful info

	for rows.Next() {
		var grant string
		if err := rows.Scan(&grant); err != nil {
			return false, err
		}

		grant = strings.ToUpper(grant)

		// Extract the privileges portion between "GRANT " and " ON ".
		grantIdx := strings.Index(grant, "GRANT ")
		onIdx := strings.Index(grant, " ON ")

		if grantIdx < 0 {
			continue
		}

		// a grant without " ON " is a role grant, whose privileges are not
		// listed here and can include writes; treat it as not read-only
		// rather than skipping it.
		if onIdx < 0 {
			return false, nil
		}

		privs := grant[grantIdx+len("GRANT ") : onIdx]

		if strings.Contains(privs, "ALL PRIVILEGES") {
			return false, nil
		}

		// column-level grants carry their columns in parentheses — "SELECT
		// (a, b)" — and those inner commas would break the privilege list
		// apart, so the column lists go before the split does.
		privs = _mysqlColumnList.ReplaceAllString(privs, "")

		for p := range strings.SplitSeq(privs, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}

			if _, ok := _mysqlReadOnlyPrivileges[p]; !ok {
				return false, nil
			}
		}
	}

	if err := rows.Err(); err != nil {
		return false, err
	}

	return true, nil
}

// mysqlNormalizeValue converts native driver row values into the
// JSON-shaped values the rest of the pipeline expects, so a result reads
// the same before and after it goes through JSON. The driver hands strings
// over as []byte, FLOAT as float32 and integers as int64 or uint64; dates
// become RFC3339 strings. An unsigned BIGINT too large for int64 comes as
// decimal bytes, so colType says it is a number.
func mysqlNormalizeValue(v any, colType string) any {
	switch val := v.(type) {
	case []byte:
		if colType == "UNSIGNED BIGINT" {
			if n, err := strconv.ParseUint(string(val), 10, 64); err == nil {
				return float64(n)
			}
		}

		return string(val)
	case float32:
		return float64(val)
	case int64:
		return float64(val)
	case uint64:
		return float64(val)
	case time.Time:
		return val.Format(time.RFC3339Nano)
	default:
		return v
	}
}

// mysqlParseTimestamp parses a timestamp value from a MySQL result row.
// It handles float64 (unix seconds), int64 (unix seconds), and string (unix seconds or RFC3339) values.
func mysqlParseTimestamp(v any) (int64, bool) {
	switch val := v.(type) {
	case float64:
		return int64(val), true
	case int64:
		return val, true
	case string:
		// MySQL types a $__timeGroup bucket as DECIMAL, which the driver
		// hands over as []byte and Query converts to a string.
		if n, err := strconv.ParseFloat(val, 64); err == nil {
			return int64(n), true
		}

		t, err := time.Parse(time.RFC3339Nano, val)
		if err != nil {
			t, err = time.Parse(time.RFC3339, val)
			if err != nil {
				return 0, false
			}
		}

		return t.Unix(), true
	case []byte:
		s := string(val)

		// Try parsing as a number first.
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(n), true
		}

		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t, err = time.Parse(time.RFC3339, s)
			if err != nil {
				return 0, false
			}
		}

		return t.Unix(), true
	default:
		return 0, false
	}
}

// mysqlParseNumericValue parses a numeric value from a MySQL result row.
// It handles float64, int64, and []byte (for DECIMAL columns).
func mysqlParseNumericValue(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case int64:
		return float64(val), true
	case []byte:
		f, err := strconv.ParseFloat(string(val), 64)
		if err != nil {
			return 0, false
		}

		return f, true
	case string:
		// the driver hands DECIMAL over as []byte, which Query converts to
		// a string before the columns are classified; without this the
		// column reads as a label and the chart reports a data mismatch.
		f, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return 0, false
		}

		return f, true
	default:
		return 0, false
	}
}

// mysqlQueryError maps a failure the query text itself caused to a
// user-facing invalid-query error, leaving everything else as an internal
// one. Numbers 1064–1149 cover the parser and semantic errors.
func mysqlQueryError(err error) error {
	if mysqlErr, ok := errors.AsType[*mysql.MySQLError](err); ok && mysqlErr.Number >= 1064 && mysqlErr.Number <= 1149 {
		return NewInvalidQueryError(mysqlErr.Message)
	}

	return fmt.Errorf("error executing query: %w", err)
}
