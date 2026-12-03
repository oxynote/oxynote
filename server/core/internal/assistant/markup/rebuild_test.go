package markup

import (
	"cmp"
	"errors"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Rebuild(t *testing.T) {
	t.Parallel()

	root := loadFixture(t, "all_blocks")

	table, ok := root.FindByUID("tbl1")
	require.True(t, ok)

	params, ok := root.FindByUID("pl1")
	require.True(t, ok)

	cc := map[string]struct {
		Stored  document.Block
		UID     string
		Markup  string
		Pos     Position
		Result  string
		Written string
		Err     error
	}{
		"Row before a row": {
			Stored:  table,
			UID:     "tr2",
			Markup:  "<tr><td>db</td><td>Cy</td></tr>",
			Pos:     PositionBefore,
			Result:  "tr0 th1 th2 tr1 td1 td2 tdp2 tdp3 * * * tr2 td3 td4",
			Written: "* * *",
		},
		"Row after the last row": {
			Stored:  table,
			UID:     "tr2",
			Markup:  "<tr><td>db</td><td>Cy</td></tr>",
			Pos:     PositionAfter,
			Result:  "tr0 th1 th2 tr1 td1 td2 tdp2 tdp3 tr2 td3 td4 * * *",
			Written: "* * *",
		},
		"Cell written without its id keeps it": {
			Stored:  table,
			UID:     "td4",
			Markup:  "<td>Bo</td>",
			Pos:     PositionInstead,
			Result:  "tr0 th1 th2 tr1 td1 td2 tdp2 tdp3 tr2 td3 td4",
			Written: "td4",
		},
		"Cell replaced by the other kind": {
			Stored:  table,
			UID:     "td4",
			Markup:  "<th>Bo</th>",
			Pos:     PositionInstead,
			Result:  "tr0 th1 th2 tr1 td1 td2 tdp2 tdp3 tr2 td3 *",
			Written: "*",
		},
		"Row removed": {
			Stored: table,
			UID:    "tr1",
			Pos:    PositionInstead,
			Result: "tr0 th1 th2 tr2 td3 td4",
		},
		"Row rewritten keeping two of its ids": {
			Stored:  table,
			UID:     "tr2",
			Markup:  `<tr id="tr2"><td id="td3">a</td><td>b</td></tr>`,
			Pos:     PositionInstead,
			Result:  "tr0 th1 th2 tr1 td1 td2 tdp2 tdp3 tr2 td3 *",
			Written: "tr2 td3 *",
		},
		"Param after a param": {
			Stored:  params,
			UID:     "pi1",
			Markup:  `<param name="password" type="string">The secret</param>`,
			Pos:     PositionAfter,
			Result:  "pi1 *",
			Written: "*",
		},
		"Id the block does not hold": {
			Stored: table,
			UID:    "nope",
			Markup: "<td>x</td>",
			Pos:    PositionInstead,
			Err:    errors.New(`id "nope" is not in the block as you last read it; call get_document for the branch, then send the write again`),
		},
		"Markup that does not parse": {
			Stored: table,
			UID:    "td4",
			Markup: "<td>x",
			Pos:    PositionInstead,
			Err:    errors.New("line 1: <td> is never closed"),
		},
		"Paragraph a table does not take": {
			Stored: table,
			UID:    "tr2",
			Markup: "<p>x</p>",
			Pos:    PositionAfter,
			Err:    errors.New("line 1: <table> holds only <tr>, not <p>"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, written, err := Rebuild(c.Stored, c.UID, c.Markup, c.Pos)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Stored.Type, got.Type)
			assert.Equal(t, c.Stored.Attrs, got.Attrs)
			assert.Equal(t, c.Result, markNewIDs(c.Stored, IDs([]document.Block{got})[1:]))
			assert.Equal(t, c.Written, markNewIDs(c.Stored, written))
		})
	}
}

func Test_placeNodes(t *testing.T) {
	t.Parallel()

	stored := func() []node {
		nodes, err := parse(`<ul id="l"><li id="a">a</li><li id="b">b</li></ul>`)
		require.NoError(t, err)

		return nodes
	}

	cc := map[string]struct {
		UID      string
		Inserted string
		Pos      Position
		Result   string
		Found    bool
	}{
		"Before the node":               {UID: "b", Inserted: `<li id="n">n</li>`, Pos: PositionBefore, Result: "a n b", Found: true},
		"After the node":                {UID: "a", Inserted: `<li id="n">n</li>`, Pos: PositionAfter, Result: "a n b", Found: true},
		"Node replaced":                 {UID: "a", Inserted: `<li id="n">n</li>`, Pos: PositionInstead, Result: "n b", Found: true},
		"Node replaced without an id":   {UID: "a", Inserted: `<li>n</li>`, Pos: PositionInstead, Result: "a b", Found: true},
		"Node replaced by another kind": {UID: "a", Inserted: `<p>n</p>`, Pos: PositionInstead, Result: "* b", Found: true},
		"Node removed":                  {UID: "a", Pos: PositionInstead, Result: "b", Found: true},
		"Id it does not hold":           {UID: "z", Inserted: `<li>n</li>`, Pos: PositionInstead},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			inserted, err := parse(c.Inserted)
			require.NoError(t, err)

			got, found := placeNodes(stored(), c.UID, inserted, c.Pos)
			assert.Equal(t, c.Found, found)

			if !found {
				return
			}

			require.Len(t, got, 1)

			// an element without an id shows as a star.
			ids := make([]string, 0, len(got[0].children))
			for _, n := range got[0].children {
				ids = append(ids, cmp.Or(n.attrs[_attrID], "*"))
			}

			assert.Equal(t, c.Result, strings.Join(ids, " "))
		})
	}
}

func Test_nodeIDs(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Markup string
		Result []string
	}{
		"No nodes":                    {},
		"Ids at every depth":          {Markup: `<ul id="l"><li id="a">a</li><li id="b">b</li></ul><p id="p">p</p>`, Result: []string{"l", "a", "b", "p"}},
		"Node without an id kept out": {Markup: `<ul id="l"><li>a</li></ul>`, Result: []string{"l"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nodes, err := parse(c.Markup)
			require.NoError(t, err)

			assert.Equal(t, c.Result, nodeIDs(nodes))
		})
	}
}

// markNewIDs lists ids with a star for each one stored does not hold.
func markNewIDs(stored document.Block, ids []string) string {
	for i, id := range ids {
		if _, ok := stored.FindByUID(id); !ok {
			ids[i] = "*"
		}
	}

	return strings.Join(ids, " ")
}
