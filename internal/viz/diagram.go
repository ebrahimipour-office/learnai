package viz

import "encoding/json"

const (
	minNodes = 2
	maxNodes = 12
	maxEdges = 16
	maxLabel = 40
)

// Node is a box of a diagram. Style is box, state (rounded) or store (dashed).
type Node struct{ ID, Label, Style string }

// Edge is an arrow; Label may be empty.
type Edge struct{ ID, From, To, Label string }

// Diagram is the part of a diagram block that is drawn.
type Diagram struct {
	Nodes []Node
	Edges []Edge
}

// ids is what a step can show.
func (d *Diagram) ids() map[string]bool {
	ids := map[string]bool{}
	for _, n := range d.Nodes {
		ids[n.ID] = true
	}
	for _, e := range d.Edges {
		ids[e.ID] = true
	}
	return ids
}

func parseDiagram(spec []byte) (*Diagram, error) {
	var d Diagram
	if err := json.Unmarshal(spec, &d); err != nil {
		return nil, invalid("%v", err)
	}
	if n := len(d.Nodes); n < minNodes || n > maxNodes {
		return nil, invalid("%d nodes, want %d to %d", n, minNodes, maxNodes)
	}
	if n := len(d.Edges); n > maxEdges {
		return nil, invalid("%d edges, over %d", n, maxEdges)
	}
	ids := map[string]bool{} // nodes and edges share one namespace: a step names both
	id := func(s string) error {
		if !idRe.MatchString(s) {
			return invalid("id %q", s)
		}
		if ids[s] {
			return invalid("id %q is used twice", s)
		}
		ids[s] = true
		return nil
	}
	nodes := map[string]bool{}
	for i := range d.Nodes {
		n := &d.Nodes[i]
		if err := id(n.ID); err != nil {
			return nil, err
		}
		nodes[n.ID] = true
		n.Label = clean(n.Label)
		if err := length("label of "+n.ID, n.Label, 1, maxLabel); err != nil {
			return nil, err
		}
		switch n.Style {
		case "box", "state", "store":
		default:
			return nil, invalid("style %q of %s", n.Style, n.ID)
		}
	}
	for i := range d.Edges {
		e := &d.Edges[i]
		if err := id(e.ID); err != nil {
			return nil, err
		}
		if !nodes[e.From] || !nodes[e.To] || e.From == e.To {
			return nil, invalid("edge %s goes from %q to %q", e.ID, e.From, e.To)
		}
		e.Label = clean(e.Label)
		if err := length("label of "+e.ID, e.Label, 0, maxLabel); err != nil {
			return nil, err
		}
	}
	return &d, nil
}
