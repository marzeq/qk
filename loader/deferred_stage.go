package loader

import (
	"math/big"

	"github.com/marzeq/qk/parser"
	"github.com/marzeq/qk/sema"
	"github.com/marzeq/qk/shared"
	"github.com/marzeq/qk/symbols"
	"github.com/marzeq/qk/types"
)

func ConfigureDeferredStage(analyser *sema.Analyser, config StageConfig, environmentFor ...func(string) *StageEnvironment) {
	analyser.SetTarget(config.TargetTriple)
	newSelector := func(module string, root *parser.RootNode, bindings map[string]types.Type) *stageSelector {
		selector := &stageSelector{
			config: config, module: module, specializing: true,
			bindings: make(map[string]stageValue), evaluated: make(map[parser.ExpressionNode]stageValue),
			arrayLengthExpressions: make(map[parser.ExpressionNode]bool),
			unresolved:             make(map[parser.ExpressionNode]int), typeBindings: bindings,
			spreadAliases: make(map[string]bool), spreadExpressions: make(map[parser.ExpressionNode]int),
		}
		for name, bound := range bindings {
			if constant, ok := bound.(types.ConstantType); ok {
				if constant.ValueType.Equals(types.PrimitiveBool) {
					selector.bindings[name] = stageValue{kind: stageBool, boolean: constant.Value == "true", typ: types.PrimitiveBool}
				} else if integer, ok := new(big.Int).SetString(constant.Value, 10); ok {
					selector.bindings[name] = stageValue{kind: stageInteger, integer: integer, typ: constant.ValueType}
				}
			} else {
				selector.bindings[name] = stageValue{kind: stageType, typeValue: bound, typ: types.MetaType{}}
			}
		}
		if len(environmentFor) != 0 {
			selector.environment = environmentFor[0](module)
		}
		for _, node := range root.Body {
			if imported, ok := node.(*parser.ImportNode); ok {
				for _, dependency := range imported.Modules {
					if dependency == "core.build" {
						selector.coreBuildImported = true
					}
				}
			}
		}
		return selector
	}
	analyser.SetArrayRepetitionResolver(func(requests []sema.DeferredArrayRepetition) []error {
		pending := make(map[parser.ExpressionNode]int)
		byExpression := make(map[parser.ExpressionNode]sema.DeferredArrayRepetition)
		for i, request := range requests {
			expression := request.Literal.RepeatAmount
			pending[expression] = i
			byExpression[expression] = request
		}
		for len(pending) > 0 {
			var chosen parser.ExpressionNode
			var selector *stageSelector
			for expression, index := range pending {
				request := byExpression[expression]
				candidate := newSelector(request.Module, request.Root, nil)
				candidate.provisionalPending = pending
				if _, ok := candidate.readyStageExpressions(request.Root, pending)[expression]; ok && (chosen == nil || index < pending[chosen]) {
					chosen, selector = expression, candidate
				}
			}
			if chosen == nil {
				for expression := range pending {
					return []error{shared.NewError(expression.GetLoc(), "array repetition count cannot be evaluated at compile time")}
				}
			}
			request := byExpression[chosen]
			selector.primeBindings(request.Root.Body)
			global := make(map[*symbols.Symbol]bool)
			for _, node := range request.Root.Body {
				if declaration, ok := node.(*parser.DeclarationNode); ok && declaration.Symbol != nil {
					global[declaration.Symbol] = true
				}
			}
			local := walkProvisionalSyntax(chosen, func(node parser.Node) bool {
				identifier, ok := node.(*parser.IdentifierNode)
				if !ok || identifier.Symbol == nil || identifier.Symbol.Kind != symbols.SymbolKindVariable {
					return false
				}
				symbol := identifier.Symbol
				if symbol.InlineComptime {
					if value, ok := new(big.Int).SetString(symbol.ComptimeInteger, 0); ok {
						selector.bindings[identifier.Name] = stageValue{kind: stageInteger, integer: value, typ: symbol.Type}
					}
					return false
				}
				return !global[symbol] && symbol.DefinitionModule == ""
			})
			if local {
				return []error{shared.NewError(request.Literal.GetLoc(), "array repetition count must be a compile-time integer")}
			}
			selector.unresolved[chosen] = pending[chosen]
			selector.arrayLengthExpressions[chosen] = true
			if err := selector.evaluateUnresolved(request.Root); err != nil {
				return []error{err}
			}
			value := selector.evaluated[chosen]
			if value.kind != stageInteger || value.integer == nil {
				return []error{shared.NewError(chosen.GetLoc(), "array repetition count must be a compile-time integer")}
			}
			if !value.integer.IsInt64() || value.integer.Int64() != int64(request.Length) {
				return []error{shared.NewError(request.Literal.GetLoc(), "cannot assign repeated literal of length %s to %v", value.integer, request.Literal.GetType())}
			}
			loc := chosen.GetLoc()
			request.Literal.RepeatAmount = &parser.IntegerLiteralNode{Value: value.integer.String(), Type: types.PrimitiveUsz, ResolvedType: &parser.ResolvedTypeNode{Value: types.PrimitiveUsz, Loc: loc}, Loc: loc}
			delete(pending, chosen)
		}
		return nil
	})
	selectNode := func(selector *stageSelector, node parser.Node, root *parser.RootNode) error {
		if _, err := selector.selectNode(node); err != nil {
			return err
		}
		if !selector.needsIR {
			return nil
		}
		if err := selector.evaluateUnresolved(root); err != nil {
			return err
		}
		selector.needsIR = false
		selector.unresolved = make(map[parser.ExpressionNode]int)
		if _, err := selector.selectNode(node); err != nil {
			return err
		}
		if selector.needsIR {
			return shared.NewError(node.GetLoc(), "specialization-dependent compile-time condition cannot be evaluated")
		}
		return nil
	}
	analyser.SetDeferredStageSelector(func(function *parser.FunctionDefNode, root *parser.RootNode, bindings map[string]types.Type) error {
		selector := newSelector(function.Symbol.DefinitionModule, root, bindings)
		walkProvisionalSyntax(function, func(node parser.Node) bool {
			if literal, ok := node.(*parser.SliceLiteralNode); ok && literal.RepeatAmount != nil {
				literal.RepeatAmount = selector.inlineStageExpression(literal.RepeatAmount)
			}
			return false
		})
		return selectNode(selector, function, root)
	})
	analyser.SetDeferredTypeSelector(func(alias *parser.TypeAliasNode, root *parser.RootNode, bindings map[string]types.Type) (parser.TypeNode, error) {
		selector := newSelector(alias.Symbol.DefinitionModule, root, bindings)
		selector.stageMinimal = true
		selector.stagingAliasName = alias.Name
		if err := selectNode(selector, alias, root); err != nil {
			return nil, err
		}
		return alias.Type, nil
	})
}
