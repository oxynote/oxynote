package datasource

import (
	"encoding/json"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
)

func Test_Settings_validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings Settings
		Type     Type
		Err      error
	}{
		"OpenSearch settings that do not decode": {
			Settings: Settings(`{"index":"logs-*","pattern":"x"}`),
			Type:     TypeOpenSearch,
			Err:      ErrInvalidSettings,
		},
		"Options for a type that reads none": {
			Settings: Settings(`{"index":"logs-*"}`),
			Type:     TypeLoki,
			Err:      ErrInvalidSettings,
		},
		"Settings that are not an object": {
			Settings: Settings(`[1]`),
			Type:     TypeLoki,
			Err:      ErrInvalidSettings,
		},
		"OpenSearch settings": {
			Settings: Settings(`{"levelField":" lvl ","index":"logs-*","timeField":""}`),
			Type:     TypeOpenSearch,
		},
		"Elasticsearch settings without an index": {
			Settings: Settings(`{"timeField":"ts"}`),
			Type:     TypeElasticsearch,
			Err:      ErrInvalidSettings,
		},
		"Elasticsearch settings": {
			Settings: Settings(`{"index":"logs-*"}`),
			Type:     TypeElasticsearch,
		},
		"No settings for a type that reads none": {
			Type: TypeLoki,
		},
		"Empty object for a type that reads none": {
			Settings: Settings(`{}`),
			Type:     TypeLoki,
		},
		"Null for a type that reads none": {
			Settings: Settings(`null`),
			Type:     TypeLoki,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := c.Settings.validate(c.Type)
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_Settings_openSearch(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings Settings
		Result   processor.OpenSearchSettings
		Err      error
	}{
		"No settings": {
			Err: ErrInvalidSettings,
		},
		"Unknown option": {
			Settings: Settings(`{"index":"logs-*","pattern":"x"}`),
			Err:      ErrInvalidSettings,
		},
		"Index missing": {
			Settings: Settings(`{"timeField":"ts"}`),
			Err:      ErrInvalidSettings,
		},
		"Option named in another case": {
			Settings: Settings(`{"Index":"logs-*"}`),
			Err:      ErrInvalidSettings,
		},
		"Option given twice": {
			Settings: Settings(`{"index":"logs","index":"logs-*"}`),
			Err:      ErrInvalidSettings,
		},
		"Index of white space only": {
			Settings: Settings(`{"index":" \t"}`),
			Err:      ErrInvalidSettings,
		},
		"Index that names the current path": {
			Settings: Settings(`{"index":"."}`),
			Err:      ErrInvalidSettings,
		},
		"Index that names the parent path": {
			Settings: Settings(`{"index":" .. "}`),
			Err:      ErrInvalidSettings,
		},
		"Index only": {
			Settings: Settings(`{"index":"logs-*"}`),
			Result:   processor.OpenSearchSettings{Index: "logs-*"},
		},
		"Every option with outer white space": {
			Settings: Settings(`{"index":" logs-* ","timeField":" ts","messageField":"msg ","levelField":"\tlvl"}`),
			Result: processor.OpenSearchSettings{
				Index:        "logs-*",
				TimeField:    "ts",
				MessageField: "msg",
				LevelField:   "lvl",
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := c.Settings.openSearch()
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Settings_decode(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings Settings
		Result   processor.OpenSearchSettings
		Err      error
	}{
		"Invalid JSON": {
			Settings: Settings(`{`),
			Err:      ErrInvalidSettings,
		},
		"Unknown option": {
			Settings: Settings(`{"pattern":"x"}`),
			Err:      ErrInvalidSettings,
		},
		"Known options": {
			Settings: Settings(`{"index":"logs-*"}`),
			Result:   processor.OpenSearchSettings{Index: "logs-*"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res processor.OpenSearchSettings

			testutil.AssertEqualError(t, c.Err, c.Settings.decode(&res))
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Settings_MarshalJSON(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings Settings
		Result   string
	}{
		"No settings": {
			Result: `{"settings":{}}`,
		},
		"Options": {
			Settings: Settings(`{"index":"logs-*"}`),
			Result:   `{"settings":{"index":"logs-*"}}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := json.Marshal(struct {
				Settings Settings `json:"settings"`
			}{Settings: c.Settings})
			assert.NoError(t, err)
			assert.JSONEq(t, c.Result, string(res))
		})
	}
}

func Test_Settings_UnmarshalJSON(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		JSON   string
		Result Settings
	}{
		"Null": {
			JSON: `null`,
		},
		"Options": {
			JSON:   `{"index":"logs-*"}`,
			Result: Settings(`{"index":"logs-*"}`),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			data := []byte(c.JSON)
			s := Settings(`{"old":"x"}`)

			assert.NoError(t, s.UnmarshalJSON(data))

			// the settings must not share the decoder's buffer.
			clear(data)

			assert.Equal(t, c.Result, s)
		})
	}
}

func Test_Settings_Value(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Settings Settings
		Result   string
	}{
		"No settings": {
			Result: `{}`,
		},
		"Options": {
			Settings: Settings(`{"index":"logs-*"}`),
			Result:   `{"index":"logs-*"}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := c.Settings.Value()
			assert.NoError(t, err)
			assert.Equal(t, c.Result, string(res.([]byte)))
		})
	}
}

func Test_Settings_Scan(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Src    any
		Result Settings
		Err    error
	}{
		"Unsupported type": {
			Src: 1,
			Err: assert.AnError,
		},
		"Bytes": {
			Src:    []byte(`{"index":"logs-*"}`),
			Result: Settings(`{"index":"logs-*"}`),
		},
		"String": {
			Src:    `{}`,
			Result: Settings(`{}`),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var s Settings

			err := s.Scan(c.Src)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			// the settings must not share the driver's buffer.
			if src, ok := c.Src.([]byte); ok {
				clear(src)
			}

			assert.Equal(t, c.Result, s)
		})
	}
}
