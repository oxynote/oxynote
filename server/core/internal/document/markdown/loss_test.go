package markdown

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_LossKind_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Kind LossKind
		Err  error
	}{
		"Known kind":           {Kind: LossFootnote},
		"Known highlight kind": {Kind: LossHighlight},
		"Unknown kind":         {Kind: "table", Err: ErrInvalidLossKind},
		"Empty kind":           {Kind: "", Err: ErrInvalidLossKind},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Kind.Validate())
		})
	}
}

func Test_LossKind_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := LossFootnote.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "footnote", string(text))
}

func Test_LossKind_UnmarshalText(t *testing.T) {
	t.Parallel()

	var kind LossKind

	require.NoError(t, kind.UnmarshalText([]byte("  Footnote ")))
	assert.Equal(t, LossFootnote, kind)
}
