package markdown

import (
	"encoding/json"
	"net/url"
	"path"
)

const (
	// _docmostMetadataName is the name of the file a Docmost export lists
	// its pages in.
	_docmostMetadataName = "docmost-metadata.json"

	// _docmostSource is the source a Docmost export's metadata file names.
	_docmostSource = "docmost"
)

// docmostMetadata is the part of a Docmost export's metadata file an import
// reads.
type docmostMetadata struct {
	// Source specifies the app that made the export.
	Source string `json:"source"`

	// Pages maps each page's URL-encoded path, relative to the metadata
	// file's folder, to its metadata.
	Pages map[string]docmostPage `json:"pages"`
}

// docmostPage is the part of a page's Docmost metadata an import reads.
type docmostPage struct {
	// Position specifies where the page sits among its siblings. Positions
	// sort byte by byte.
	Position string `json:"position"`
}

// readDocmostPositions returns the position a Docmost export gives each of
// its pages, keyed by the page's path inside the import, and the metadata
// files it read them from. A metadata file that is not JSON, has another
// shape or gives no position is left out.
func readDocmostPositions(sources []Source) (map[string]string, map[string]bool, error) {
	positions := map[string]string{}
	files := map[string]bool{}

	for _, s := range sources {
		if path.Base(s.Path) != _docmostMetadataName {
			continue
		}

		data, err := s.read()
		if err != nil {
			return nil, nil, err
		}

		// a file that does not read as Docmost metadata is an ordinary file
		// of the import, so its pages keep their name order.
		var meta docmostMetadata
		if err := json.Unmarshal(data, &meta); err != nil || meta.Source != _docmostSource {
			continue
		}

		for key, p := range meta.Pages {
			rel, err := url.PathUnescape(key)
			if err != nil || p.Position == "" {
				continue
			}

			positions[path.Join(path.Dir(s.Path), rel)] = p.Position
			files[s.Path] = true
		}
	}

	return positions, files, nil
}
