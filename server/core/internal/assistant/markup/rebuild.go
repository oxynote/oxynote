package markup

import (
	"fmt"
	"slices"

	"github.com/oxynote/oxynote/server/core/internal/document"
)

// All available Position constants.
const (
	PositionBefore Position = iota + 1
	PositionAfter
	PositionInstead
)

// Position is where Rebuild puts markup against the element an id names.
type Position int

// Rebuild rebuilds stored with markup placed at the element uid names
// inside it, as Build would build the whole block. Empty markup in its
// place removes the element. It also returns the ids of the elements
// markup wrote, in order.
func Rebuild(stored document.Block, uid, markup string, pos Position) (document.Block, []string, error) {
	nodes, err := parse(Render([]document.Block{stored}))
	if err != nil {
		return document.Block{}, nil, err
	}

	inserted, err := parse(markup)
	if err != nil {
		return document.Block{}, nil, err
	}

	nodes, ok := placeNodes(nodes, uid, inserted, pos)
	if !ok {
		return document.Block{}, nil, fmt.Errorf("id %q is not in the block as you last read it; call get_document for the branch, then send the write again", uid)
	}

	blocks, err := buildNodes(nodes, stored)
	if err != nil {
		return document.Block{}, nil, err
	}

	// markup wrote the ids it names, which placeNodes may have just
	// given it, and every id the build minted.
	named := nodeIDs(inserted)
	before := IDs([]document.Block{stored})
	written := []string{}

	for _, id := range IDs(blocks[:1]) {
		if slices.Contains(named, id) || !slices.Contains(before, id) {
			written = append(written, id)
		}
	}

	return blocks[0], written, nil
}

// placeNodes places inserted at the node uid names, at any depth. It
// reports false when no node carries uid.
func placeNodes(nodes []node, uid string, inserted []node, pos Position) ([]node, bool) {
	for i, n := range nodes {
		if n.attrs[_attrID] != uid {
			if children, ok := placeNodes(n.children, uid, inserted, pos); ok {
				nodes[i].children = children

				return nodes, true
			}

			continue
		}

		switch pos {
		case PositionBefore:
			inserted = append(inserted, n)
		case PositionAfter:
			inserted = append([]node{n}, inserted...)
		case PositionInstead:
			// one element of the same kind, written without its id, is
			// the element it replaces.
			if len(inserted) == 1 && inserted[0].name == n.name && inserted[0].attrs[_attrID] == "" {
				inserted[0].attrs[_attrID] = uid
			}
		}

		return slices.Concat(nodes[:i], inserted, nodes[i+1:]), true
	}

	return nil, false
}

// nodeIDs returns the ids nodes carry, at any depth.
func nodeIDs(nodes []node) []string {
	var ids []string

	for _, n := range nodes {
		if id, ok := n.attrs[_attrID]; ok {
			ids = append(ids, id)
		}

		ids = append(ids, nodeIDs(n.children)...)
	}

	return ids
}
