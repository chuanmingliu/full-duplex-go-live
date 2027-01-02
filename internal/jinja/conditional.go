package jinja

import "fmt"

// ParseConditional accepts bounded Jinja templates for
// rendering on the conversational path.
func ParseConditional(src string) (*Template, error) {
	t, err := Parse(src)
	if err != nil {
		return nil, err
	}
	if !conditionalNodes(t.nodes, false) {
		return nil, fmt.Errorf("unsupported operation in user-prompt Jinja")
	}
	t.bounded = true
	return t, nil
}

func conditionalNodes(nodes []node, inLoop bool) bool {
	for _, n := range nodes {
		switch n := n.(type) {
		case textNode:
		case printNode:
			if !conditionalExpr(n.e) {
				return false
			}
		case setNode:
			if !conditionalExpr(n.e) {
				return false
			}
		case forNode:
			iter, ok := n.iter.(*nameExpr)
			if inLoop || !ok || (iter.name != "local_event_list" && iter.name != "relevant_faqs") || !conditionalNodes(n.body, true) || !conditionalNodes(n.orelse, true) {
				return false
			}
		case ifNode:
			for i, cond := range n.conds {
				if !conditionalExpr(cond) || !conditionalNodes(n.bodies[i], inLoop) {
					return false
				}
			}
			if !conditionalNodes(n.orelse, inLoop) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func conditionalExpr(e expr) bool {
	switch x := e.(type) {
	case nil, *litExpr, *nameExpr:
		return true
	case *attrExpr:
		return conditionalExpr(x.e)
	case *indexExpr:
		return conditionalExpr(x.e) && conditionalExpr(x.index)
	case *condExpr:
		return conditionalExpr(x.test) && conditionalExpr(x.then) && conditionalExpr(x.orelse)
	case *boolExpr:
		return conditionalExpr(x.l) && conditionalExpr(x.r)
	case *notExpr:
		return conditionalExpr(x.e)
	case *testExpr:
		switch x.name {
		case "defined", "undefined", "none", "boolean", "true", "false":
			return len(x.args) == 0 && conditionalExpr(x.e)
		}
		return false
	case *negExpr:
		_, ok := x.e.(*litExpr)
		return ok
	case *dictExpr:
		for i, k := range x.keys {
			if _, ok := k.(*litExpr); !ok {
				return false
			}
			if _, ok := x.values[i].(*litExpr); !ok {
				return false
			}
		}
		return true
	case *binExpr:
		_, l := x.l.(*litExpr)
		_, r := x.r.(*litExpr)
		return x.op == "+" && (l || r) && conditionalExpr(x.l) && conditionalExpr(x.r)
	case *filterExpr:
		switch x.name {
		case "string", "int", "length", "random":
			return len(x.args) == 0 && len(x.kwargs) == 0 && conditionalExpr(x.e)
		case "replace":
			if len(x.args) != 2 || len(x.kwargs) != 0 {
				return false
			}
			a, ok := x.args[0].(*litExpr)
			b, ok2 := x.args[1].(*litExpr)
			return ok && ok2 && a.v != "" && b.v == "" && conditionalExpr(x.e)
		}
		return false
	case *callExpr:
		if n, ok := x.fn.(*nameExpr); ok {
			if n.name == "range" {
				return len(x.args) == 1 && len(x.kwargs) == 0 && conditionalExpr(x.args[0])
			}
			if n.name == "namespace" && len(x.args) == 0 {
				for _, a := range x.kwargs {
					if _, ok := a.(*litExpr); !ok {
						return false
					}
				}
				return true
			}
		}
		a, ok := x.fn.(*attrExpr)
		if !ok || !conditionalExpr(a.e) || len(x.kwargs) != 0 {
			return false
		}
		if a.name == "strip" {
			return len(x.args) == 0
		}
		if a.name != "get" || len(x.args) > 2 {
			return false
		}
		for _, arg := range x.args {
			if !conditionalExpr(arg) {
				return false
			}
		}
		return true
	case *listExpr:
		for _, arg := range x.items {
			if !conditionalExpr(arg) {
				return false
			}
		}
		return true
	case *compareExpr:
		for _, arg := range x.rest {
			if !conditionalExpr(arg) {
				return false
			}
		}
		return conditionalExpr(x.first)
	default:
		return false
	}
}
