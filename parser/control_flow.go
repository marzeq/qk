package parser

import (
	"github.com/marzeq/qk/attributes"
	"github.com/marzeq/qk/tokeniser"
	"github.com/marzeq/qk/types"
)

// BlockResult returns the expression yielded when the block reaches its end.
func BlockResult(block *BlockNode) (ExpressionNode, bool) {
	if block == nil || !block.Expression || len(block.Body) == 0 {
		return nil, false
	}
	expr, ok := block.Body[len(block.Body)-1].(ExpressionNode)
	if !ok {
		return nil, false
	}
	if nested, ok := expr.(*BlockNode); ok && !nested.Expression {
		return nil, false
	}
	if conditional, ok := expr.(*IfNode); ok && !conditional.Expression {
		return nil, false
	}
	if match, ok := expr.(*MatchNode); ok && !match.Expression {
		return nil, false
	}
	return expr, true
}

// NodeFallsThrough reports whether execution can continue past a node.
func NodeFallsThrough(node Node) bool {
	switch n := node.(type) {
	case *ControlKeywordNode:
		return n.Keyword != tokeniser.KeywordReturn &&
			n.Keyword != tokeniser.KeywordBreak &&
			n.Keyword != tokeniser.KeywordContinue
	case *DeclarationNode:
		return n.Value == nil || NodeFallsThrough(n.Value)
	case *AssignmentNode:
		return (n.Assignee == nil || NodeFallsThrough(n.Assignee)) && (n.Value == nil || NodeFallsThrough(n.Value))
	case *ForNode:
		switch len(n.ExprsOrStmts) {
		case 1:
			return NodeFallsThrough(n.ExprsOrStmts[0])
		case 3:
			if !NodeFallsThrough(n.ExprsOrStmts[0]) || !NodeFallsThrough(n.ExprsOrStmts[1]) {
				return false
			}
			if deferred, ok := n.ExprsOrStmts[0].(*DeferNode); ok {
				return NodeFallsThrough(deferred.Action)
			}
			return true
		}
		return true
	case *RangeForNode:
		return NodeFallsThrough(n.Start) && NodeFallsThrough(n.End)
	case *ForEachNode:
		return NodeFallsThrough(n.Iterable)
	case *SliceExprNode:
		return NodeFallsThrough(n.Subject) &&
			(n.Start == nil || NodeFallsThrough(n.Start)) &&
			(n.End == nil || NodeFallsThrough(n.End))
	case *IndexExprNode:
		return NodeFallsThrough(n.Subject) && NodeFallsThrough(n.Index)
	case *SliceLiteralNode:
		if n.RepeatValue != nil {
			if !NodeFallsThrough(n.RepeatValue) {
				return false
			}
			if _, isArray := types.Underlying(n.GetType()).(types.ArrayType); !isArray && n.RepeatAmount != nil {
				return NodeFallsThrough(n.RepeatAmount)
			}
			return true
		}
		for _, element := range n.Elements {
			if !NodeFallsThrough(element) {
				return false
			}
		}
		return true
	case *BlockNode:
		var deferred []Node
		for _, child := range n.Body {
			if action, ok := child.(*DeferNode); ok {
				deferred = append(deferred, action.Action)
				continue
			}
			if !NodeFallsThrough(child) {
				return false
			}
		}
		for i := len(deferred) - 1; i >= 0; i-- {
			if !NodeFallsThrough(deferred[i]) {
				return false
			}
		}
		return true
	case *IfNode:
		if !NodeFallsThrough(n.IfBranch.Condition) {
			return false
		}
		if NodeFallsThrough(n.IfBranch.Node) {
			return true
		}
		for _, branch := range n.ElseIfBranches {
			if !NodeFallsThrough(branch.Condition) {
				return false
			}
			if NodeFallsThrough(branch.Node) {
				return true
			}
		}
		return n.ElseBranch == nil || NodeFallsThrough(n.ElseBranch)
	case *MatchNode:
		for _, arm := range n.Arms {
			if NodeFallsThrough(arm.Body) {
				return true
			}
		}
		return false
	case *FunctionCallNode:
		if n.Symbol == nil && n.Callee != nil && !NodeFallsThrough(n.Callee) {
			return false
		}
		for _, arg := range n.Args {
			if !NodeFallsThrough(arg) {
				return false
			}
		}
		return n.Symbol == nil || n.Symbol.Attributes.Get(attributes.AttributeTypeNoReturn) == nil
	default:
		return true
	}
}
