package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_newReport(t *testing.T) {
	t.Parallel()

	skipped := []Skipped{{Path: "a", Reason: SkipHidden}}

	r := newReport(skipped)
	r.Skip("b", SkipTooLarge)

	assert.Equal(t, Report{Losses: []LossGroup{}, Skipped: []Skipped{{Path: "a", Reason: SkipHidden}, {Path: "b", Reason: SkipTooLarge}}}, r)
	assert.Equal(t, []Skipped{{Path: "a", Reason: SkipHidden}}, skipped)
}

func Test_Report_addLosses(t *testing.T) {
	t.Parallel()

	r := newReport(nil)

	r.addLosses("a.md", []Loss{{Kind: LossTableAsCode, Line: 2}, {Kind: LossFootnote, Line: 5}, {Kind: LossTableAsCode, Line: 9}})

	assert.Equal(t, []LossGroup{
		{Kind: LossTableAsCode, Count: 2, Places: []Place{{Path: "a.md", Line: 2}, {Path: "a.md", Line: 9}}},
		{Kind: LossFootnote, Count: 1, Places: []Place{{Path: "a.md", Line: 5}}},
	}, r.Losses)
}

func Test_Report_addLoss(t *testing.T) {
	t.Parallel()

	r := newReport(nil)

	for i := range _maxPlaces + 2 {
		r.addLoss(LossHTMLBlock, Place{Path: "a.md", Line: i + 1})
	}

	assert.Len(t, r.Losses, 1)
	assert.Equal(t, _maxPlaces+2, r.Losses[0].Count)
	assert.Len(t, r.Losses[0].Places, _maxPlaces)
}

func Test_Report_Skip(t *testing.T) {
	t.Parallel()

	r := newReport(nil)

	r.Skip("a.png", SkipNotStored)

	assert.Equal(t, []Skipped{{Path: "a.png", Reason: SkipNotStored}}, r.Skipped)
}
