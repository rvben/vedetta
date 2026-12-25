package config

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// inlineAliases replaces every alias to an anchor inside gone with a copy of
// what it names. Dropping gone would otherwise leave aliases to an unknown
// anchor, and a file that does not load.
func inlineAliases(root, gone *yaml.Node) error {
	anchors := make(map[*yaml.Node]bool)
	var collect func(*yaml.Node)
	collect = func(n *yaml.Node) {
		if n.Anchor != "" {
			anchors[n] = true
		}
		for _, child := range n.Content {
			collect(child)
		}
	}
	collect(gone)
	return inlineAnchors(root, gone, anchors)
}

// inlineAnchors replaces every alias to one of the anchors, except those inside
// skip, with a copy of what it names.
func inlineAnchors(root, skip *yaml.Node, anchors map[*yaml.Node]bool) error {
	if len(anchors) == 0 {
		return nil
	}
	// The decoder refuses an anchor that contains itself and aliases that
	// multiply without bound. Copying either would not end.
	var whole any
	if err := root.Decode(&whole); err != nil {
		return fmt.Errorf("reading shared settings: %w", err)
	}
	var inline func(*yaml.Node)
	inline = func(n *yaml.Node) {
		if n == skip {
			return
		}
		for i, child := range n.Content {
			if child.Kind == yaml.AliasNode && anchors[child.Alias] {
				child = copyWithoutAnchors(child.Alias)
				n.Content[i] = child
			}
			inline(child)
		}
	}
	inline(root)
	return nil
}

// copyWithoutAnchors copies what n stands for. The copy has no aliases, as the
// same name can belong to another anchor at the place the copy goes to.
func copyWithoutAnchors(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return copyWithoutAnchors(n.Alias)
	}
	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = copyWithoutAnchors(child)
	}
	return &c
}
