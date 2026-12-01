package markdown

// _maxPlaces is the most places a report lists for one kind of loss.
const _maxPlaces = 20

// Report is what an import changed or left out.
type Report struct {
	// Losses specifies the losses, one group per kind, in the order the
	// kinds first came up.
	Losses []LossGroup `json:"losses"`

	// Skipped specifies the files the import left out.
	Skipped []Skipped `json:"skipped"`
}

// LossGroup is every loss of one kind in an import.
type LossGroup struct {
	// Kind specifies what changed.
	Kind LossKind `json:"kind"`

	// Count specifies how many times it changed.
	Count int `json:"count"`

	// Places specifies where, for at most _maxPlaces of them.
	Places []Place `json:"places"`
}

// Place is where a loss happened.
type Place struct {
	// Path specifies the file's path inside the import.
	Path string `json:"path"`

	// Line specifies the 1-based line, or 0 when the loss has none.
	Line int `json:"line,omitempty"`
}

// newReport returns a report that lists skipped.
func newReport(skipped []Skipped) Report {
	return Report{
		Losses:  []LossGroup{},
		Skipped: append([]Skipped{}, skipped...),
	}
}

// addLosses adds the losses found in the file at path.
func (r *Report) addLosses(path string, losses []Loss) {
	for _, l := range losses {
		r.addLoss(l.Kind, Place{Path: path, Line: l.Line})
	}
}

// addLoss adds one loss of kind at place.
func (r *Report) addLoss(kind LossKind, place Place) {
	for i := range r.Losses {
		if g := &r.Losses[i]; g.Kind == kind {
			g.Count++

			if len(g.Places) < _maxPlaces {
				g.Places = append(g.Places, place)
			}

			return
		}
	}

	r.Losses = append(r.Losses, LossGroup{Kind: kind, Count: 1, Places: []Place{place}})
}

// Skip adds a file the import left out.
func (r *Report) Skip(path string, reason SkipReason) {
	r.Skipped = append(r.Skipped, Skipped{Path: path, Reason: reason})
}
