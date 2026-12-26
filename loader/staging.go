package loader

import (
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/marzeq/qk/attributes"
	"github.com/marzeq/qk/ir"
	"github.com/marzeq/qk/parser"
	"github.com/marzeq/qk/sema"
	"github.com/marzeq/qk/shared"
	qktarget "github.com/marzeq/qk/target"
	"github.com/marzeq/qk/tokeniser"
	"github.com/marzeq/qk/types"
)

type StageReleaseMode uint8

const (
	StageDebug StageReleaseMode = iota
	StageRelease
)

type StageConfig struct {
	TargetTriple string
	ReleaseMode  StageReleaseMode
	Freestanding bool
	Context      StageContext
}

type StageContext uint8

const (
	StageRuntime StageContext = iota
	StageCompileTime
)

// StageEnvironment supplies already selected dependency modules to compile-time
// evaluation. Staging clones these modules before running the ordinary semantic
// and IR pipelines, so it gets normal import resolution without mutating the
// frontend's real semantic state.
type StageEnvironment struct {
	Modules                map[string]*ModuleInfo
	Order                  []string
	TrustedStandardLibrary bool
}

type stageKind uint8

const (
	stageBool stageKind = iota
	stageInteger
	stageFloat
	stageEnum
	stageEnumLiteral
	stageType
	stageFields
	stageVoid
	stageSlice
)

type stageValue struct {
	kind       stageKind
	boolean    bool
	integer    *big.Int
	floating   string
	typ        types.Type
	domain     string
	name       string
	typeValue  types.Type
	irValue    ir.EvalValue
	elements   []parser.StaticValue
	backingKey string
}

type stageSelector struct {
	config                 StageConfig
	module                 string
	bindings               map[string]stageValue
	evaluated              map[parser.ExpressionNode]stageValue
	statementExpressions   map[parser.ExpressionNode]bool
	unresolved             map[parser.ExpressionNode]int
	provisionalPending     map[parser.ExpressionNode]int
	arrayLengthExpressions map[parser.ExpressionNode]bool
	nextExpressionOrder    int
	needsIR                bool
	syntheticID            int
	environment            *StageEnvironment
	coreBuildImported      bool
	inFunction             bool
	parameterizedFunction  *parser.FunctionDefNode
	parameterizedAlias     *parser.TypeAliasNode
	specializing           bool
	stageMinimal           bool
	stagingAliasName       string
	typeBindings           map[string]types.Type
	typeFunctions          map[string]bool
	typeCalls              map[*parser.NamedTypeNode]parser.ExpressionNode
	spreadAliases          map[string]bool
	spreadExpressions      map[parser.ExpressionNode]int
	deferredExpressions    map[parser.ExpressionNode]int
	currentAlias           string
}

func (s *stageSelector) deferExpression(expression parser.ExpressionNode) {
	if _, exists := s.unresolved[expression]; !exists {
		s.unresolved[expression] = s.nextExpressionOrder
		s.nextExpressionOrder++
	}
}

// SelectCompileTime lowers unresolved staged expressions through the ordinary
// semantic and IR pipelines, evaluates them, and removes parsed when nodes.
func SelectCompileTime(root *parser.RootNode, module string, config StageConfig) error {
	return selectCompileTime(root, module, config, nil)
}

func selectCompileTime(root *parser.RootNode, module string, config StageConfig, environment *StageEnvironment) error {
	if err := lowerTypeFunctions(root); err != nil {
		return err
	}
	selector := &stageSelector{
		config: config, module: module,
		bindings: make(map[string]stageValue), evaluated: make(map[parser.ExpressionNode]stageValue),
		statementExpressions:   make(map[parser.ExpressionNode]bool),
		arrayLengthExpressions: make(map[parser.ExpressionNode]bool),
		unresolved:             make(map[parser.ExpressionNode]int), environment: environment,
		typeFunctions: make(map[string]bool), typeCalls: make(map[*parser.NamedTypeNode]parser.ExpressionNode),
		spreadAliases:     make(map[string]bool),
		spreadExpressions: make(map[parser.ExpressionNode]int),
	}
	for _, node := range root.Body {
		if function, ok := node.(*parser.FunctionDefNode); ok && isTypeMarker(function.RetTypeNode) {
			selector.typeFunctions[function.Name] = true
		}
		if imported, ok := node.(*parser.ImportNode); ok {
			for _, module := range imported.Modules {
				if module == "core.build" {
					selector.coreBuildImported = true
				}
			}
		}
	}
	if environment != nil {
		for moduleName, module := range environment.Modules {
			if module == nil || module.Root == nil {
				continue
			}
			for _, node := range module.Root.Body {
				if function, ok := node.(*parser.FunctionDefNode); ok && isTypeMarker(function.RetTypeNode) && function.Pub {
					selector.typeFunctions[moduleName+"."+function.Name] = true
				}
			}
		}
	}
	selector.primeBindings(root.Body)
	body, err := selector.selectBody(root.Body)
	if err != nil {
		return err
	}
	root.Body = body
	if len(selector.spreadExpressions) != 0 {
		pending := selector.unresolved
		selector.unresolved = selector.spreadExpressions
		selector.deferredExpressions = pending
		if err := selector.evaluateUnresolved(root); err != nil {
			return err
		}
		selector.unresolved = pending
		selector.deferredExpressions = nil
		for expression := range selector.spreadExpressions {
			delete(selector.unresolved, expression)
		}
		selector.spreadExpressions = make(map[parser.ExpressionNode]int)
		selector.spreadAliases = make(map[string]bool)
		selector.needsIR = len(selector.unresolved) != 0
		body, err = selector.selectBody(root.Body)
		if err != nil {
			return err
		}
		root.Body = body
	}
	for selector.needsIR {
		allPending := selector.unresolved
		selector.provisionalPending = allPending
		selector.unresolved = selector.readyStageExpressions(root, allPending)
		if len(selector.unresolved) == 0 {
			var first parser.ExpressionNode
			var firstOrder int
			for expression, order := range allPending {
				if first == nil || order < firstOrder {
					first, firstOrder = expression, order
				}
			}
			if first != nil {
				return shared.NewError(first.GetLoc(), "compile-time expressions have cyclic or unavailable dependencies")
			}
			return fmt.Errorf("compile-time selection has no evaluable expressions")
		}
		if err := selector.evaluateUnresolved(root); err != nil {
			return err
		}
		selector.provisionalPending = nil
		selector.needsIR = false
		selector.unresolved = make(map[parser.ExpressionNode]int)
		body, err = selector.selectBody(root.Body)
		if err != nil {
			return err
		}
		root.Body = body
	}
	for index, node := range root.Body {
		declaration, ok := node.(*parser.DeclarationNode)
		if !ok || declaration.Mutable || len(declaration.ParameterizedParameters) != 0 {
			continue
		}
		value, ok := declaration.Value.(*parser.TypeValueExprNode)
		if !ok {
			continue
		}
		resolved, ok := value.Value.(*parser.ResolvedTypeNode)
		if !ok {
			continue
		}
		root.Body[index] = &parser.TypeAliasNode{Name: declaration.Name, Type: resolved, Transparent: true, Pub: declaration.Pub, Loc: declaration.Loc}
	}
	return nil
}

// SelectCompileTimeRoots selects a module's parsed files together, preserving
// same-module compile-time visibility independently of file discovery order.
func SelectCompileTimeRoots(roots []*parser.RootNode, module string, config StageConfig) error {
	return SelectCompileTimeRootsWithEnvironment(roots, module, config, nil)
}

// SelectCompileTimeRootsWithEnvironment selects a module while making its
// already selected dependencies available through ordinary imports.
func SelectCompileTimeRootsWithEnvironment(roots []*parser.RootNode, module string, config StageConfig, environment *StageEnvironment) error {
	if len(roots) == 0 {
		return nil
	}
	combined := &parser.RootNode{Loc: roots[0].Loc}
	owners := make(map[string]*parser.RootNode, len(roots))
	for _, root := range roots {
		combined.Body = append(combined.Body, root.Body...)
		owners[root.Loc.FilePath] = root
		root.Body = nil
	}
	if err := selectCompileTime(combined, module, config, environment); err != nil {
		return err
	}
	for _, node := range combined.Body {
		owner := owners[node.GetLoc().FilePath]
		if owner == nil {
			owner = roots[0]
		}
		owner.Body = append(owner.Body, node)
	}
	return nil
}

func (s *stageSelector) primeBindings(body []parser.Node) {
	remaining := make(map[*parser.DeclarationNode]bool)
	for _, node := range body {
		if declaration, ok := node.(*parser.DeclarationNode); ok && declaration.Comptime {
			remaining[declaration] = true
		}
	}
	for progress := true; progress; {
		progress = false
		for declaration := range remaining {
			value, resolved, err := s.evaluate(declaration.Value)
			if err != nil || !resolved {
				continue
			}
			s.bindings[declaration.Name] = value
			delete(remaining, declaration)
			progress = true
		}
	}
}

func (s *stageSelector) selectBody(body []parser.Node) ([]parser.Node, error) {
	var result []parser.Node
	for _, node := range body {
		selected, err := s.selectNode(node)
		if err != nil {
			return nil, err
		}
		result = append(result, selected...)
	}
	return result, nil
}

func (s *stageSelector) selectNode(node parser.Node) ([]parser.Node, error) {
	switch node := node.(type) {
	case *parser.WhenNode:
		selected, resolved, err := s.selectWhen(node)
		if err != nil {
			return nil, err
		}
		if !resolved {
			return []parser.Node{node}, nil
		}
		return selected, nil
	case *parser.CompilerDirectiveNode:
		if err := s.evaluateDirective(node); err != nil {
			return nil, err
		}
		if _, unresolved := s.unresolved[node.Condition]; unresolved {
			return []parser.Node{node}, nil
		}
		return nil, nil
	case *parser.ModuleNode:
		for index, attribute := range node.Attributes {
			if link, ok := attribute.(attributes.ModuleAttributeLink); ok {
				if link.CompileTimeLinks == nil {
					link.CompileTimeLinks = append(make([]attributes.Link, 0, len(link.Links)), link.Links...)
					node.Attributes[index] = link
				}
				continue
			}
			parsed, ok := attribute.(parser.ParsedLinkAttribute)
			if !ok {
				continue
			}
			previousContext := s.config.Context
			s.config.Context = StageRuntime
			links, resolved, err := s.selectLinkItems(parsed.Items)
			s.config.Context = previousContext
			if err != nil {
				return nil, err
			}
			if !resolved {
				continue
			}
			s.config.Context = StageCompileTime
			compileTimeLinks, compileTimeResolved, compileTimeErr := s.selectLinkItems(parsed.Items)
			s.config.Context = previousContext
			if compileTimeErr != nil {
				return nil, compileTimeErr
			}
			if compileTimeResolved {
				node.Attributes[index] = attributes.ModuleAttributeLink{Links: links,
					CompileTimeLinks: append(make([]attributes.Link, 0, len(compileTimeLinks)), compileTimeLinks...)}
			}
		}
	case *parser.DeclarationNode:
		if prefix, ok := node.Value.(*parser.CompileTimeExpressionNode); ok {
			markLayoutCompileTime(prefix.Operand)
		}
		if node.Comptime && (s.inFunction && isLayoutPrefix(node.Value) || isEmbedPrefix(node.Value)) {
			node.Comptime = false
		}
		if node.Comptime {
			if value, resolved, err := s.evaluate(node.Value); err != nil {
				return nil, err
			} else if resolved {
				if value.kind == stageEnumLiteral {
					if annotation, ok := node.TypeNode.(*parser.NamedTypeNode); ok {
						value.kind = stageEnum
						value.domain = annotation.Name
						if annotation.ModName != "" {
							value.domain = annotation.ModName + "." + annotation.Name
						}
					}
				}
				s.bindings[node.Name] = value
				node.Value = stageLiteral(value, node.Value.GetLoc())
				if node.TypeNode == nil {
					node.TypeNode = stageTypeNode(value, node.NameLoc)
				}
			} else {
				s.needsIR = true
				s.deferExpression(node.Value)
			}
		}
		var err error
		node.Value, err = s.selectExpression(node.Value)
		if err != nil {
			return nil, err
		}
		node.TypeNode, err = s.selectType(node.TypeNode)
		if err != nil {
			return nil, err
		}
	case *parser.TypeAliasNode:
		previousAlias := s.parameterizedAlias
		previousCurrentAlias := s.currentAlias
		s.currentAlias = node.Name
		if len(node.ParameterizedParameters) != 0 {
			s.parameterizedAlias = node
		}
		defer func() { s.parameterizedAlias, s.currentAlias = previousAlias, previousCurrentAlias }()
		var err error
		node.Type, err = s.selectType(node.Type)
		if err != nil {
			return nil, err
		}
		for _, method := range node.Methods {
			if _, err := s.selectNode(method); err != nil {
				return nil, err
			}
		}
	case *parser.FunctionDefNode:
		previousFunction := s.inFunction
		previousParameterizedFunction := s.parameterizedFunction
		s.inFunction = true
		if node.IsParameterized() {
			s.parameterizedFunction = node
		}
		defer func() { s.inFunction, s.parameterizedFunction = previousFunction, previousParameterizedFunction }()
		var err error
		for _, arg := range node.Args {
			arg.Type, err = s.selectType(arg.Type)
			if err != nil {
				return nil, err
			}
			arg.Default, err = s.selectExpression(arg.Default)
			if err != nil {
				return nil, err
			}
		}
		node.RetTypeNode, err = s.selectType(node.RetTypeNode)
		if err != nil {
			return nil, err
		}
		if block, ok := node.Body.(*parser.BlockNode); ok {
			selected, err := s.selectBody(block.Body)
			if err != nil {
				return nil, err
			}
			block.Body = selected
		} else if expression, ok := node.Body.(parser.ExpressionNode); ok {
			node.Body, err = s.selectExpression(expression)
			if err != nil {
				return nil, err
			}
		}
	case *parser.BlockNode:
		selected, err := s.selectBody(node.Body)
		if err != nil {
			return nil, err
		}
		node.Body = selected
	case *parser.IfNode:
		var err error
		node.IfBranch.Condition, err = s.selectExpression(node.IfBranch.Condition)
		if err != nil {
			return nil, err
		}
		if _, err = s.selectNode(node.IfBranch.Node); err != nil {
			return nil, err
		}
		for index := range node.ElseIfBranches {
			branch := &node.ElseIfBranches[index]
			branch.Condition, err = s.selectExpression(branch.Condition)
			if err != nil {
				return nil, err
			}
			if _, err = s.selectNode(branch.Node); err != nil {
				return nil, err
			}
		}
		if node.ElseBranch != nil {
			if _, err = s.selectNode(node.ElseBranch); err != nil {
				return nil, err
			}
		}
	case *parser.ForNode:
		selected, err := s.selectBody(node.ExprsOrStmts)
		if err != nil {
			return nil, err
		}
		node.ExprsOrStmts = selected
		if _, err = s.selectNode(node.Body); err != nil {
			return nil, err
		}
	case *parser.RangeForNode:
		var err error
		node.Start, err = s.selectExpression(node.Start)
		if err != nil {
			return nil, err
		}
		node.End, err = s.selectExpression(node.End)
		if err != nil {
			return nil, err
		}
		if _, err = s.selectNode(node.Body); err != nil {
			return nil, err
		}
	case *parser.ForEachNode:
		var err error
		node.Iterable, err = s.selectExpression(node.Iterable)
		if err != nil {
			return nil, err
		}
		if _, err = s.selectNode(node.Body); err != nil {
			return nil, err
		}
	case *parser.MatchNode:
		var err error
		for index := range node.Subjects {
			node.Subjects[index], err = s.selectExpression(node.Subjects[index])
			if err != nil {
				return nil, err
			}
		}
		for index := range node.Arms {
			arm := &node.Arms[index]
			arm.Guard, err = s.selectExpression(arm.Guard)
			if err != nil {
				return nil, err
			}
			arm.Body, err = s.selectExpression(arm.Body)
			if err != nil {
				return nil, err
			}
		}
	case *parser.ControlKeywordNode:
		var err error
		node.ReturnValue, err = s.selectExpression(node.ReturnValue)
		if err != nil {
			return nil, err
		}
		for index := range node.ReturnValues {
			node.ReturnValues[index], err = s.selectExpression(node.ReturnValues[index])
			if err != nil {
				return nil, err
			}
		}
	case *parser.DeferNode:
		selected, err := s.selectNode(node.Action)
		if err != nil {
			return nil, err
		}
		if len(selected) == 0 {
			return nil, nil
		}
		if len(selected) == 1 {
			node.Action = selected[0]
		}
	case *parser.AssignmentNode:
		var err error
		node.Value, err = s.selectExpression(node.Value)
		if err != nil {
			return nil, err
		}
	case *parser.MultiDeclarationNode:
		var err error
		node.Value, err = s.selectExpression(node.Value)
		if err != nil {
			return nil, err
		}
	default:
		if expression, ok := node.(parser.ExpressionNode); ok {
			if prefix, ok := expression.(*parser.CompileTimeExpressionNode); ok {
				s.statementExpressions[prefix] = true
				if _, evaluated := s.evaluated[prefix]; evaluated {
					return nil, nil
				}
			}
			selected, err := s.selectExpression(expression)
			if err != nil {
				return nil, err
			}
			if _, prefix := expression.(*parser.CompileTimeExpressionNode); prefix && selected != expression {
				return nil, nil
			}
			return []parser.Node{selected}, nil
		}
	}
	return []parser.Node{node}, nil
}

func (s *stageSelector) selectExpression(expression parser.ExpressionNode) (parser.ExpressionNode, error) {
	if expression == nil {
		return nil, nil
	}
	if when, ok := expression.(*parser.WhenNode); ok {
		value, resolved, err := s.selectWhenValue(when)
		if err != nil || !resolved {
			return expression, err
		}
		return s.selectExpression(value.(parser.ExpressionNode))
	}
	var err error
	switch node := expression.(type) {
	case *parser.BlockNode:
		_, err = s.selectNode(node)
	case *parser.IfNode:
		_, err = s.selectNode(node)
	case *parser.MatchNode:
		_, err = s.selectNode(node)
	case *parser.UnaryOpNode:
		node.Operand, err = s.selectExpression(node.Operand)
	case *parser.StaticTypeNode:
		node.Operand, err = s.selectExpression(node.Operand)
	case *parser.FieldAccessNode:
		node.Subject, err = s.selectExpression(node.Subject)
	case *parser.ReprNode:
		node.Operand, err = s.selectExpression(node.Operand)
	case *parser.LambdaNode:
		node.Body, err = s.selectExpression(node.Body)
	case *parser.InlineAsmNode:
		for index := range node.Inputs {
			node.Inputs[index].Value, err = s.selectExpression(node.Inputs[index].Value)
			if err != nil {
				break
			}
		}
	case *parser.SizeOfNode:
		node.Operand, err = s.selectType(node.Operand)
		if err == nil {
			node.Expression, err = s.selectExpression(node.Expression)
		}
	case *parser.SizeOfExprNode:
		node.Operand, err = s.selectExpression(node.Operand)
	case *parser.EmbedNode:
		if node.PathExpr != nil {
			value, resolved, evaluateErr := s.evaluate(node.PathExpr)
			if evaluateErr != nil {
				return nil, evaluateErr
			}
			if !resolved {
				if s.parameterizedFunction != nil {
					s.parameterizedFunction.DeferredStage = true
					return expression, nil
				}
				s.needsIR = true
				s.deferExpression(node.PathExpr)
				return expression, nil
			}
			path, pathErr := stageEmbedPath(value)
			if pathErr != nil {
				return nil, shared.NewError(node.PathExpr.GetLoc(), "%s", pathErr)
			}
			node.Path = path
			node.PathExpr = nil
		}
	case *parser.AlignOfNode:
		node.Operand, err = s.selectType(node.Operand)
		if err == nil {
			node.Expression, err = s.selectExpression(node.Expression)
		}
	case *parser.CompileTimeExpressionNode:
		markLayoutCompileTime(node.Operand)
		if isEmbedExpression(node.Operand) || s.inFunction && isLayoutExpression(node.Operand) {
			return s.selectExpression(node.Operand)
		}
		value, resolved, evaluationError := s.evaluate(node.Operand)
		if evaluationError != nil {
			return nil, evaluationError
		}
		if !resolved {
			if s.parameterizedFunction != nil {
				s.parameterizedFunction.DeferredStage = true
				return expression, nil
			}
			if staged, ok := s.evaluated[node]; ok {
				value, resolved = staged, true
			} else {
				s.needsIR = true
				s.deferExpression(node)
			}
		}
		if resolved {
			if value.kind == stageVoid {
				return nil, shared.NewError(node.Loc, "compile-time call returning void can only be used as a statement")
			}
			return stageLiteral(value, node.Loc), nil
		}
		return expression, nil
	case *parser.BinaryOpNode:
		node.Operand1, err = s.selectExpression(node.Operand1)
		if err == nil {
			node.Operand2, err = s.selectExpression(node.Operand2)
		}
	case *parser.FunctionCallNode:
		node.Callee, err = s.selectExpression(node.Callee)
		for index := range node.Args {
			if err != nil {
				break
			}
			node.Args[index], err = s.selectExpression(node.Args[index])
		}
	case *parser.IndexExprNode:
		node.Subject, err = s.selectExpression(node.Subject)
		if err == nil {
			node.Index, err = s.selectExpression(node.Index)
		}
	case *parser.SliceExprNode:
		node.Subject, err = s.selectExpression(node.Subject)
		if err == nil {
			node.Start, err = s.selectExpression(node.Start)
		}
		if err == nil {
			node.End, err = s.selectExpression(node.End)
		}
	case *parser.CastNode:
		node.ToType, err = s.selectType(node.ToType)
		if err == nil {
			node.Operand, err = s.selectExpression(node.Operand)
		}
	case *parser.StructLiteralNode:
		for index := range node.Fields {
			if err != nil {
				break
			}
			node.Fields[index].R, err = s.selectExpression(node.Fields[index].R)
		}
	case *parser.SliceLiteralNode:
		for index := range node.Elements {
			if err != nil {
				break
			}
			node.Elements[index], err = s.selectExpression(node.Elements[index])
		}
		if err == nil {
			node.RepeatValue, err = s.selectExpression(node.RepeatValue)
		}
		if err == nil {
			node.RepeatAmount, err = s.selectExpression(node.RepeatAmount)
		}
	}
	return expression, err
}

func isLayoutPrefix(expression parser.ExpressionNode) bool {
	prefix, ok := expression.(*parser.CompileTimeExpressionNode)
	return ok && isLayoutExpression(prefix.Operand)
}

func isEmbedPrefix(expression parser.ExpressionNode) bool {
	if cast, ok := expression.(*parser.CastNode); ok {
		return isEmbedPrefix(cast.Operand)
	}
	prefix, ok := expression.(*parser.CompileTimeExpressionNode)
	return ok && isEmbedExpression(prefix.Operand)
}

func stageEmbedPath(value stageValue) (string, error) {
	if value.kind != stageSlice || value.typ == nil || !value.typ.Equals(types.StrType()) {
		return "", fmt.Errorf("embed path must be a compile-time str")
	}
	path := make([]byte, len(value.elements))
	for i, element := range value.elements {
		byteValue, err := strconv.ParseUint(element.Integer, 10, 8)
		if err != nil {
			return "", fmt.Errorf("embed path contains an invalid byte")
		}
		path[i] = byte(byteValue)
	}
	return string(path), nil
}

func isEmbedExpression(expression parser.ExpressionNode) bool {
	if cast, ok := expression.(*parser.CastNode); ok {
		return isEmbedExpression(cast.Operand)
	}
	_, ok := expression.(*parser.EmbedNode)
	return ok
}

func isLayoutExpression(expression parser.ExpressionNode) bool {
	switch expression.(type) {
	case *parser.SizeOfNode, *parser.SizeOfExprNode, *parser.AlignOfNode, *parser.OffsetOfNode, *parser.EmbedNode:
		return true
	}
	return false
}

func markLayoutCompileTime(expression parser.ExpressionNode) bool {
	switch node := expression.(type) {
	case *parser.CastNode:
		return markLayoutCompileTime(node.Operand)
	case *parser.SizeOfNode:
		node.CompileTime = true
	case *parser.SizeOfExprNode:
		node.CompileTime = true
	case *parser.AlignOfNode:
		node.CompileTime = true
	case *parser.OffsetOfNode:
		node.CompileTime = true
	case *parser.EmbedNode:
		node.CompileTime = true
	default:
		return false
	}
	return true
}

func (s *stageSelector) selectType(typeNode parser.TypeNode) (parser.TypeNode, error) {
	if typeNode == nil {
		return nil, nil
	}
	if when, ok := typeNode.(*parser.WhenNode); ok {
		value, resolved, err := s.selectWhenValue(when)
		if err != nil || !resolved {
			return typeNode, err
		}
		return s.selectType(value.(parser.TypeNode))
	}
	var err error
	switch node := typeNode.(type) {
	case *parser.DistinctTypeNode:
		node.Base, err = s.selectType(node.Base)
	case *parser.ConstantTypeNode:
		if value, resolved, evaluationError := s.evaluate(node.Value); evaluationError != nil {
			return nil, evaluationError
		} else if resolved {
			node.Value = stageLiteral(value, node.Loc)
		} else if s.parameterizedAlias != nil && !s.specializing {
			s.parameterizedAlias.DeferredStage = true
		} else {
			s.needsIR = true
			s.deferExpression(node.Value)
		}
	case *parser.NamedTypeNode:
		functionName := node.Name
		if node.ModName != "" {
			functionName = node.ModName + "." + node.Name
		}
		if s.typeFunctions[functionName] {
			call := s.typeCalls[node]
			if call == nil {
				arguments := make([]parser.ExpressionNode, 0, len(node.TypeArguments))
				for _, argument := range node.TypeArguments {
					expression := typeArgumentExpression(argument)
					if expression == nil {
						return nil, shared.NewError(argument.GetLoc(), "type-function argument is not a type value")
					}
					arguments = append(arguments, expression)
				}
				callee := &parser.IdentifierNode{Name: node.Name, Module: node.ModName, Loc: node.Loc}
				call = &parser.FunctionCallNode{Callee: callee, Name: callee, Args: arguments, Loc: node.Loc}
				s.typeCalls[node] = call
			}
			if value, resolved, evaluationError := s.evaluate(call); evaluationError != nil {
				return nil, evaluationError
			} else if resolved {
				if value.kind != stageType {
					return nil, shared.NewError(node.Loc, "type function did not return a type")
				}
				return &parser.ResolvedTypeNode{Value: value.typeValue, Loc: node.Loc}, nil
			}
			s.needsIR = true
			s.deferExpression(call)
			return node, nil
		}
		for index := range node.TypeArguments {
			if err != nil {
				break
			}
			node.TypeArguments[index], err = s.selectType(node.TypeArguments[index])
		}
	case *parser.ReprTypeNode:
		node.Operand, err = s.selectType(node.Operand)
	case *parser.PointerTypeNode:
		node.BaseType, err = s.selectType(node.BaseType)
	case *parser.SliceTypeNode:
		node.ElementType, err = s.selectType(node.ElementType)
	case *parser.ArrayTypeNode:
		node.ElementType, err = s.selectType(node.ElementType)
		if err == nil {
			node.Length, err = s.selectExpression(node.Length)
			node.Length = s.inlineStageExpression(node.Length)
			if err == nil {
				if value, resolved := s.evaluated[node.Length]; resolved {
					node.Length = stageLiteral(value, node.Length.GetLoc())
				} else if _, literal := node.Length.(*parser.IntegerLiteralNode); !literal {
					if !s.specializing && (s.parameterizedFunction != nil || s.parameterizedAlias != nil) {
						if s.parameterizedFunction != nil {
							s.parameterizedFunction.DeferredStage = true
						}
						if s.parameterizedAlias != nil {
							s.parameterizedAlias.DeferredStage = true
						}
					} else {
						s.arrayLengthExpressions[node.Length] = true
						s.needsIR = true
						s.deferExpression(node.Length)
					}
				}
			}
		}
	case *parser.DynTypeNode:
		node.TraitType, err = s.selectType(node.TraitType)
	case *parser.FunctionTypeNode:
		for index := range node.Parameters {
			if err != nil {
				break
			}
			node.Parameters[index], err = s.selectType(node.Parameters[index])
		}
		if err == nil {
			node.ReturnType, err = s.selectType(node.ReturnType)
		}
	case *parser.MultipleReturnTypeNode:
		for index := range node.Types {
			if err != nil {
				break
			}
			node.Types[index], err = s.selectType(node.Types[index])
		}
	case *parser.StructTypeNode:
		fields := make([]parser.StructField, 0, len(node.Fields))
		seen := make(map[string]bool)
		for _, field := range node.Fields {
			if field.Spread != nil {
				if s.parameterizedAlias != nil && !s.specializing {
					s.parameterizedAlias.DeferredStage = true
					fields = append(fields, field)
					continue
				}
				value, resolved, evaluationError := s.evaluate(field.Spread)
				if evaluationError != nil {
					return nil, evaluationError
				}
				if !resolved {
					s.needsIR = true
					s.deferExpression(field.Spread)
					s.spreadExpressions[field.Spread] = s.unresolved[field.Spread]
					if s.currentAlias != "" {
						s.spreadAliases[s.currentAlias] = true
					}
					fields = append(fields, field)
					continue
				}
				if value.kind != stageFields {
					return nil, shared.NewError(field.Spread.GetLoc(), "field spread requires []core.types.FieldSpec")
				}
				members, fieldError := value.irValue.FieldSpecs()
				if fieldError != nil {
					return nil, shared.NewError(field.Spread.GetLoc(), "%v", fieldError)
				}
				for _, member := range members {
					if member.L == "" || seen[member.L] {
						return nil, shared.NewError(field.Spread.GetLoc(), "duplicate or empty struct field %q", member.L)
					}
					seen[member.L] = true
					fields = append(fields, parser.StructField{Name: member.L, Type: &parser.ResolvedTypeNode{Value: member.R, Loc: field.Spread.GetLoc()}})
				}
				continue
			}
			field.Type, err = s.selectType(field.Type)
			if err != nil {
				return nil, err
			}
			if field.Name != "" {
				if seen[field.Name] {
					return nil, shared.NewError(node.Loc, "duplicate struct field %q", field.Name)
				}
				seen[field.Name] = true
			}
			fields = append(fields, field)
		}
		node.Fields = fields
	case *parser.FlagsTypeNode:
		node.Underlying, err = s.selectType(node.Underlying)
	case *parser.UnionTypeNode:
		node.TagType, err = s.selectType(node.TagType)
		for index := range node.Fields {
			if err != nil {
				break
			}
			node.Fields[index].Type, err = s.selectType(node.Fields[index].Type)
		}
		for variantIndex := range node.Variants {
			for fieldIndex := range node.Variants[variantIndex].Fields {
				if err != nil {
					break
				}
				field := &node.Variants[variantIndex].Fields[fieldIndex]
				field.Type, err = s.selectType(field.Type)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	var methods []*parser.FunctionDefNode
	switch node := typeNode.(type) {
	case *parser.StructTypeNode:
		methods = node.Methods
	case *parser.EnumTypeNode:
		methods = node.Methods
	case *parser.FlagsTypeNode:
		methods = node.Methods
	case *parser.UnionTypeNode:
		methods = node.Methods
	case *parser.DistinctTypeNode:
		methods = node.Methods
	}
	for _, method := range methods {
		if _, err = s.selectNode(method); err != nil {
			return nil, err
		}
	}
	return typeNode, err
}

func (s *stageSelector) inlineStageExpression(expression parser.ExpressionNode) parser.ExpressionNode {
	switch node := expression.(type) {
	case *parser.IdentifierNode:
		if value, found := s.bindings[node.Name]; found &&
			(value.kind == stageBool || value.kind == stageInteger || value.kind == stageFloat || value.kind == stageType) {
			return stageLiteral(value, node.Loc)
		}
	case *parser.UnaryOpNode:
		node.Operand = s.inlineStageExpression(node.Operand)
	case *parser.BinaryOpNode:
		node.Operand1 = s.inlineStageExpression(node.Operand1)
		node.Operand2 = s.inlineStageExpression(node.Operand2)
	case *parser.CastNode:
		node.Operand = s.inlineStageExpression(node.Operand)
	case *parser.FunctionCallNode:
		for index := range node.Args {
			node.Args[index] = s.inlineStageExpression(node.Args[index])
		}
	case *parser.SizeOfNode, *parser.AlignOfNode, *parser.OffsetOfNode:
		if value, resolved, err := s.evaluate(expression); err == nil && resolved {
			return stageLiteral(value, expression.GetLoc())
		}
	}
	return expression
}

func (s *stageSelector) selectWhen(node *parser.WhenNode) ([]parser.Node, bool, error) {
	for index := range node.Branches {
		branch := &node.Branches[index]
		branch.Condition = s.inlineStageExpression(branch.Condition)
		value, resolved, err := s.evaluate(branch.Condition)
		if err != nil {
			return nil, false, err
		}
		if !resolved {
			if s.parameterizedFunction != nil {
				s.parameterizedFunction.DeferredStage = true
				return nil, false, nil
			}
			s.needsIR = true
			s.deferExpression(branch.Condition)
			return nil, false, nil
		}
		if value.kind != stageBool {
			return nil, false, shared.NewError(branch.Condition.GetLoc(), "compile-time condition must be boolean")
		}
		if value.boolean {
			body, err := s.selectBody(branch.Body)
			return body, true, err
		}
	}
	body, err := s.selectBody(node.ElseBody)
	return body, true, err
}

func (s *stageSelector) selectWhenValue(node *parser.WhenNode) (parser.Node, bool, error) {
	for index := range node.Branches {
		branch := &node.Branches[index]
		branch.Condition = s.inlineStageExpression(branch.Condition)
		condition, resolved, err := s.evaluate(branch.Condition)
		if err != nil || !resolved {
			if err == nil {
				if s.parameterizedFunction != nil {
					s.parameterizedFunction.DeferredStage = true
				} else if s.parameterizedAlias != nil && !s.specializing {
					s.parameterizedAlias.DeferredStage = true
				} else {
					s.needsIR = true
					s.deferExpression(branch.Condition)
				}
			}
			return nil, resolved, err
		}
		if condition.kind != stageBool {
			return nil, false, shared.NewError(branch.Condition.GetLoc(), "compile-time condition must be boolean")
		}
		if condition.boolean {
			if directive, ok := branch.Value.(*parser.CompilerDirectiveNode); ok {
				return nil, true, s.evaluateDirective(directive)
			}
			if nested, ok := branch.Value.(*parser.WhenNode); ok {
				return s.selectWhenValue(nested)
			}
			return branch.Value, true, nil
		}
	}
	if directive, ok := node.ElseValue.(*parser.CompilerDirectiveNode); ok {
		return nil, true, s.evaluateDirective(directive)
	}
	if nested, ok := node.ElseValue.(*parser.WhenNode); ok {
		return s.selectWhenValue(nested)
	}
	return node.ElseValue, true, nil
}

func (s *stageSelector) selectLinkItems(items []parser.LinkItemNode) ([]attributes.Link, bool, error) {
	var links []attributes.Link
	for _, item := range items {
		if item.Link != nil {
			links = append(links, *item.Link)
			continue
		}
		if item.Directive != nil {
			if err := s.evaluateDirective(item.Directive); err != nil {
				return nil, false, err
			}
			if _, unresolved := s.unresolved[item.Directive.Condition]; unresolved {
				return nil, false, nil
			}
			continue
		}
		if item.When != nil {
			selected, resolved, err := s.selectLinkWhen(item.When)
			if err != nil || !resolved {
				return nil, resolved, err
			}
			links = append(links, selected...)
		}
	}
	return links, true, nil
}

func (s *stageSelector) selectLinkWhen(node *parser.LinkWhenNode) ([]attributes.Link, bool, error) {
	for _, branch := range node.Branches {
		condition, resolved, err := s.evaluate(branch.Condition)
		if err != nil || !resolved {
			if err == nil {
				s.needsIR = true
				s.deferExpression(branch.Condition)
			}
			return nil, resolved, err
		}
		if condition.kind != stageBool {
			return nil, false, shared.NewError(branch.Condition.GetLoc(), "@link condition must be boolean")
		}
		if condition.boolean {
			return s.selectLinkItems(branch.Items)
		}
	}
	return s.selectLinkItems(node.ElseItems)
}

func (s *stageSelector) evaluateDirective(node *parser.CompilerDirectiveNode) error {
	if node.Name == "compiler_error" {
		return shared.NewError(node.NameLoc, "%s", node.Message)
	}
	condition, resolved, err := s.evaluate(node.Condition)
	if err != nil {
		return err
	}
	if !resolved {
		if s.parameterizedFunction != nil {
			s.parameterizedFunction.DeferredStage = true
		} else {
			s.needsIR = true
		}
		s.deferExpression(node.Condition)
		return nil
	}
	if condition.kind != stageBool || !condition.boolean {
		loc := node.Condition.GetLoc()
		source := []rune(loc.SourceText)
		expression := "<unknown condition>"
		if loc.Offset >= 0 && loc.EndOffset >= loc.Offset && loc.EndOffset <= len(source) {
			expression = string(source[loc.Offset:loc.EndOffset])
		}
		message := "assertion " + expression + " failed"
		if node.HasMessage {
			message += ": " + node.Message
		}
		return shared.NewError(node.Loc, "%s", message)
	}
	return nil
}

func stageLiteral(value stageValue, loc shared.Location) parser.ExpressionNode {
	if value.kind == stageSlice {
		return &parser.StaticSliceNode{Elements: value.elements, BackingKey: value.backingKey, ResolvedType: &parser.ResolvedTypeNode{Value: value.typ, Loc: loc}, Loc: loc, Type: value.typ}
	}
	if value.kind == stageType {
		return &parser.TypeValueExprNode{Value: &parser.ResolvedTypeNode{Value: value.typeValue, Loc: loc}, ValueType: value.typeValue, Loc: loc}
	}
	if value.kind == stageEnum || value.kind == stageEnumLiteral {
		return &parser.EnumLiteralNode{Variant: value.name, Loc: loc}
	}
	if value.kind == stageBool {
		text := string(tokeniser.KeywordFalse)
		if value.boolean {
			text = string(tokeniser.KeywordTrue)
		}
		return &parser.BoolLiteralNode{Value: text, Loc: loc}
	}
	var resolved *parser.ResolvedTypeNode
	if value.typ != nil && !types.IsUntyped(value.typ) {
		resolved = &parser.ResolvedTypeNode{Value: value.typ, Loc: loc}
	}
	if value.kind == stageFloat {
		return &parser.FloatLiteralNode{Value: value.floating, ResolvedType: resolved, Loc: loc}
	}
	return &parser.IntegerLiteralNode{Value: value.integer.String(), ResolvedType: resolved, Loc: loc}
}

func resolvedLiteralType(node *parser.ResolvedTypeNode) types.Type {
	if node == nil {
		return nil
	}
	return node.Value
}

func stageTypeNode(value stageValue, loc shared.Location) parser.TypeNode {
	if value.kind == stageSlice {
		return &parser.ResolvedTypeNode{Value: value.typ, Loc: loc}
	}
	if value.kind == stageType {
		return &parser.ResolvedTypeNode{Value: value.typeValue, Loc: loc}
	}
	if value.kind == stageEnum {
		names := map[string]string{
			"OS": "OperatingSystem", "Arch": "Architecture",
			"Environment": "TargetEnvironment", "ReleaseMode": "BuildMode",
			"HostOS": "OperatingSystem", "HostArch": "Architecture",
			"HostEnvironment": "TargetEnvironment", "Context": "ExecutionContext",
		}
		if name := names[value.domain]; name != "" {
			return &parser.NamedTypeNode{ModName: "core.build", Name: name, Loc: loc}
		}
	}
	primitive, ok := types.Underlying(value.typ).(types.PrimitiveType)
	if !ok || primitive == types.PrimitiveVoid {
		return nil
	}
	return &parser.NamedTypeNode{Name: string(primitive), Loc: loc}
}

func typeArgumentExpression(node parser.TypeNode) parser.ExpressionNode {
	switch node := node.(type) {
	case *parser.ConstantTypeNode:
		return node.Value
	case *parser.NamedTypeNode:
		identifier := &parser.IdentifierNode{Name: node.Name, Module: node.ModName, Loc: node.Loc}
		if len(node.TypeArguments) == 0 {
			return identifier
		}
		return &parser.TypeValueExprNode{Value: node, Loc: node.Loc}
	case *parser.ResolvedTypeNode:
		return &parser.TypeValueExprNode{Value: node, ValueType: node.Value, Loc: node.Loc}
	case *parser.PointerTypeNode:
		base := typeArgumentExpression(node.BaseType)
		if base == nil {
			return nil
		}
		return &parser.TypePointerExprNode{Base: base, Mutable: node.Mutable, Loc: node.Loc}
	default:
		return &parser.TypeValueExprNode{Value: node, Loc: node.GetLoc()}
	}
}

func (s *stageSelector) resolveStageType(node parser.TypeNode) (types.Type, bool) {
	switch typed := node.(type) {
	case *parser.NamedTypeNode:
		if typed.ModName != "" || len(typed.TypeArguments) != 0 {
			return nil, false
		}
		if value, ok := s.typeBindings[typed.Name]; ok {
			if _, constant := value.(types.ConstantType); constant {
				return nil, false
			}
			return value, true
		}
		switch typed.Name {
		case "i8":
			return types.PrimitiveI8, true
		case "i16":
			return types.PrimitiveI16, true
		case "i32":
			return types.PrimitiveI32, true
		case "i64":
			return types.PrimitiveI64, true
		case "u8":
			return types.PrimitiveU8, true
		case "u16":
			return types.PrimitiveU16, true
		case "u32":
			return types.PrimitiveU32, true
		case "u64":
			return types.PrimitiveU64, true
		case "f32":
			return types.PrimitiveF32, true
		case "f64":
			return types.PrimitiveF64, true
		case "isz":
			return types.PrimitiveIsz, true
		case "usz":
			return types.PrimitiveUsz, true
		case "bool":
			return types.PrimitiveBool, true
		}
	case *parser.PointerTypeNode:
		base, ok := s.resolveStageType(typed.BaseType)
		if ok {
			return types.PointerType{Base: base, Mutable: typed.Mutable}, true
		}
	case *parser.SliceTypeNode:
		base, ok := s.resolveStageType(typed.ElementType)
		if ok {
			return types.SliceType{Base: base, Mutable: typed.Mutable}, true
		}
	}
	return nil, false
}

func (s *stageSelector) evaluate(node parser.ExpressionNode) (stageValue, bool, error) {
	if value, ok := s.evaluated[node]; ok {
		return value, true, nil
	}
	switch node := node.(type) {
	case *parser.CompileTimeExpressionNode:
		return s.evaluate(node.Operand)
	case *parser.BoolLiteralNode:
		return stageValue{kind: stageBool, boolean: node.Value == string(tokeniser.KeywordTrue)}, true, nil
	case *parser.IntegerLiteralNode:
		value, ok := new(big.Int).SetString(node.Value, 0)
		if !ok {
			return stageValue{}, false, shared.NewError(node.Loc, "invalid compile-time integer")
		}
		return stageValue{kind: stageInteger, integer: value, typ: resolvedLiteralType(node.ResolvedType)}, true, nil
	case *parser.FloatLiteralNode:
		return stageValue{kind: stageFloat, floating: node.Value, typ: resolvedLiteralType(node.ResolvedType)}, true, nil
	case *parser.EnumLiteralNode:
		return stageValue{kind: stageEnumLiteral, name: node.Variant}, true, nil
	case *parser.IdentifierNode:
		value, ok := s.bindings[node.Name]
		return value, ok, nil
	case *parser.SizeOfNode:
		resolved, ok := s.resolveStageType(node.Operand)
		if !ok {
			return stageValue{}, false, nil
		}
		size, _, err := qktarget.LayoutOf(resolved, s.config.TargetTriple)
		if err != nil {
			return stageValue{}, false, shared.NewError(node.Loc, "%v", err)
		}
		return stageValue{kind: stageInteger, integer: big.NewInt(int64(size)), typ: types.PrimitiveUsz}, true, nil
	case *parser.AlignOfNode:
		resolved, ok := s.resolveStageType(node.Operand)
		if !ok {
			return stageValue{}, false, nil
		}
		_, align, err := qktarget.LayoutOf(resolved, s.config.TargetTriple)
		if err != nil {
			return stageValue{}, false, shared.NewError(node.Loc, "%v", err)
		}
		return stageValue{kind: stageInteger, integer: big.NewInt(int64(align)), typ: types.PrimitiveUsz}, true, nil
	case *parser.OffsetOfNode:
		resolved, ok := s.resolveStageType(node.Operand)
		if !ok {
			return stageValue{}, false, nil
		}
		offset, err := qktarget.OffsetOf(resolved, node.Field, s.config.TargetTriple)
		if err != nil {
			return stageValue{}, false, shared.NewError(node.Loc, "%v", err)
		}
		return stageValue{kind: stageInteger, integer: big.NewInt(int64(offset)), typ: types.PrimitiveUsz}, true, nil
	case *parser.FieldAccessNode:
		if name, ok := coreBuildField(node); ok && s.coreBuildImported {
			value, resolved := s.targetValue(name)
			return value, resolved, nil
		}
		return stageValue{}, false, nil
	case *parser.UnaryOpNode:
		operand, resolved, err := s.evaluate(node.Operand)
		if err != nil || !resolved {
			return stageValue{}, resolved, err
		}
		if node.Op == parser.UnaryOpLogicalNot && operand.kind == stageBool {
			operand.boolean = !operand.boolean
			return operand, true, nil
		}
		if node.Op == parser.UnaryOpNegate && operand.kind == stageInteger {
			return stageValue{kind: stageInteger, integer: new(big.Int).Neg(operand.integer)}, true, nil
		}
		if node.Op == parser.UnaryOpNegate && operand.kind == stageFloat {
			value := operand.floating
			if strings.HasPrefix(value, "-") {
				value = strings.TrimPrefix(value, "-")
			} else {
				value = "-" + value
			}
			return stageValue{kind: stageFloat, floating: value}, true, nil
		}
		return stageValue{}, false, shared.NewError(node.Loc, "invalid compile-time unary operation")
	case *parser.BinaryOpNode:
		return s.evaluateBinary(node)
	case *parser.FunctionCallNode:
		return stageValue{}, false, nil
	default:
		return stageValue{}, false, nil
	}
}

func coreBuildField(node *parser.FieldAccessNode) (string, bool) {
	module, ok := node.Subject.(*parser.FieldAccessNode)
	if !ok || module.Field.Name != "build" {
		return "", false
	}
	root, ok := module.Subject.(*parser.IdentifierNode)
	if !ok || root.Name != "core" {
		return "", false
	}
	fields := map[string]string{
		"os": "OS", "arch": "Arch", "environment": "Environment",
		"host_os": "HostOS", "host_arch": "HostArch", "host_environment": "HostEnvironment",
		"context":      "Context",
		"release_mode": "ReleaseMode", "pointer_bits": "PointerBits",
		"c_char_signed": "CCharSigned", "has_libc": "TargetHasLibc",
		"has_filesystem": "TargetHasFilesystem", "has_environment": "TargetHasEnvironment",
		"has_process_exit": "TargetHasProcessExit",
	}
	name, ok := fields[node.Field.Name]
	return name, ok
}

func (s *stageSelector) evaluateBinary(node *parser.BinaryOpNode) (stageValue, bool, error) {
	left, resolved, err := s.evaluate(node.Operand1)
	if err != nil || !resolved {
		return stageValue{}, resolved, err
	}
	right, resolved, err := s.evaluate(node.Operand2)
	if err != nil || !resolved {
		return stageValue{}, resolved, err
	}
	switch node.Op {
	case parser.BinaryOpLogicalAnd, parser.BinaryOpLogicalOr:
		if left.kind != stageBool || right.kind != stageBool {
			return stageValue{}, false, shared.NewError(node.Loc, "logical compile-time operation requires booleans")
		}
		value := left.boolean && right.boolean
		if node.Op == parser.BinaryOpLogicalOr {
			value = left.boolean || right.boolean
		}
		return stageValue{kind: stageBool, boolean: value}, true, nil
	case parser.BinaryOpEqual, parser.BinaryOpNotEqual:
		if left.typ != nil && left.typ.Equals(types.StrType()) || right.typ != nil && right.typ.Equals(types.StrType()) {
			return stageValue{}, false, shared.NewError(node.Loc, "string values cannot be compared for equality; use the eq method")
		}
		equal := stageEqual(left, right)
		if node.Op == parser.BinaryOpNotEqual {
			equal = !equal
		}
		return stageValue{kind: stageBool, boolean: equal}, true, nil
	case parser.BinaryOpAdd, parser.BinaryOpSubtract, parser.BinaryOpMultiply, parser.BinaryOpDivide, parser.BinaryOpModulo:
		if left.kind != stageInteger || right.kind != stageInteger {
			return stageValue{}, false, shared.NewError(node.Loc, "compile-time arithmetic requires integers")
		}
		value := new(big.Int)
		switch node.Op {
		case parser.BinaryOpAdd:
			value.Add(left.integer, right.integer)
		case parser.BinaryOpSubtract:
			value.Sub(left.integer, right.integer)
		case parser.BinaryOpMultiply:
			value.Mul(left.integer, right.integer)
		case parser.BinaryOpDivide:
			if right.integer.Sign() == 0 {
				return stageValue{}, false, shared.NewError(node.Loc, "division by zero")
			}
			value.Quo(left.integer, right.integer)
		case parser.BinaryOpModulo:
			if right.integer.Sign() == 0 {
				return stageValue{}, false, shared.NewError(node.Loc, "division by zero")
			}
			value.Rem(left.integer, right.integer)
		}
		return stageValue{kind: stageInteger, integer: value}, true, nil
	case parser.BinaryOpLess, parser.BinaryOpLessEqual, parser.BinaryOpGreater, parser.BinaryOpGreaterEqual:
		if left.kind != stageInteger || right.kind != stageInteger {
			return stageValue{}, false, shared.NewError(node.Loc, "compile-time comparison requires integers")
		}
		comparison := left.integer.Cmp(right.integer)
		value := comparison < 0
		if node.Op == parser.BinaryOpLessEqual {
			value = comparison <= 0
		}
		if node.Op == parser.BinaryOpGreater {
			value = comparison > 0
		}
		if node.Op == parser.BinaryOpGreaterEqual {
			value = comparison >= 0
		}
		return stageValue{kind: stageBool, boolean: value}, true, nil
	}
	return stageValue{}, false, nil
}

func stageEqual(left, right stageValue) bool {
	if left.kind == stageEnum && right.kind == stageEnumLiteral {
		return left.name == right.name
	}
	if right.kind == stageEnum && left.kind == stageEnumLiteral {
		return right.name == left.name
	}
	if left.kind != right.kind {
		return false
	}
	if left.kind == stageBool {
		return left.boolean == right.boolean
	}
	if left.kind == stageInteger {
		return left.integer.Cmp(right.integer) == 0
	}
	if left.kind == stageFloat {
		return left.floating == right.floating
	}
	return left.domain == right.domain && left.name == right.name
}

func (s *stageSelector) targetValue(name string) (stageValue, bool) {
	facts := qktarget.Facts(s.config.TargetTriple, s.config.Freestanding)
	host := qktarget.Facts("", false)
	switch name {
	case "Context":
		value := "Runtime"
		if s.config.Context == StageCompileTime {
			value = "CompileTime"
		}
		return stageValue{kind: stageEnum, domain: "Context", name: value}, true
	case "HostOS":
		return stageValue{kind: stageEnum, domain: "HostOS", name: host.OS}, true
	case "HostArch":
		return stageValue{kind: stageEnum, domain: "HostArch", name: host.Architecture}, true
	case "HostEnvironment":
		return stageValue{kind: stageEnum, domain: "HostEnvironment", name: host.Environment}, true
	case "PointerBits":
		return stageValue{kind: stageInteger, integer: big.NewInt(int64(facts.PointerBits))}, true
	case "CCharSigned":
		return stageValue{kind: stageBool, boolean: facts.CCharSigned}, true
	case "ReleaseMode":
		value := "Debug"
		if s.config.ReleaseMode == StageRelease {
			value = "Release"
		}
		return stageValue{kind: stageEnum, domain: "ReleaseMode", name: value}, true
	case "OS":
		return stageValue{kind: stageEnum, domain: "OS", name: facts.OS}, true
	case "Arch":
		return stageValue{kind: stageEnum, domain: "Arch", name: facts.Architecture}, true
	case "Environment":
		return stageValue{kind: stageEnum, domain: "Environment", name: facts.Environment}, true
	case "TargetHasLibc", "TargetHasFilesystem", "TargetHasEnvironment", "TargetHasProcessExit":
		return stageValue{kind: stageBool, boolean: facts.HasHostedCapabilities}, true
	}
	return stageValue{}, false
}

// Select expressions whose referenced declarations do not themselves contain
// pending array lengths or repeated-slice sizes. Later passes resolve the rest.
func (s *stageSelector) readyStageExpressions(root *parser.RootNode, pending map[parser.ExpressionNode]int) map[parser.ExpressionNode]int {
	blocked := make(map[string]bool)
	for _, raw := range root.Body {
		switch node := raw.(type) {
		case *parser.FunctionDefNode:
			if s.hasPendingProvisionalSyntax(node) {
				blocked[node.Name] = true
			}
		case *parser.DeclarationNode:
			if s.hasPendingProvisionalSyntax(node) {
				blocked[node.Name] = true
			}
		case *parser.TypeAliasNode:
			if s.hasPendingProvisionalSyntax(node) {
				blocked[node.Name] = true
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, raw := range root.Body {
			var name string
			var body parser.Node
			switch node := raw.(type) {
			case *parser.FunctionDefNode:
				name, body = node.Name, node.Body
			case *parser.DeclarationNode:
				name, body = node.Name, node.Value
			default:
				continue
			}
			if blocked[name] {
				continue
			}
			references := make(map[string]bool)
			collectStageFunctionReferences(body, references)
			for reference := range references {
				if blocked[reference] {
					blocked[name] = true
					changed = true
					break
				}
			}
		}
	}
	ready := make(map[parser.ExpressionNode]int)
	for expression, order := range pending {
		references := make(map[string]bool)
		collectStageFunctionReferences(expression, references)
		available := true
		for name := range references {
			if blocked[name] {
				available = false
				break
			}
		}
		if available {
			ready[expression] = order
		}
	}
	return ready
}

func (s *stageSelector) evaluateUnresolved(root *parser.RootNode) error {
	staged := &parser.RootNode{Loc: root.Loc}
	// An initializer containing an unresolved staged repetition count cannot
	// be lowered until that count has been evaluated. Exclude it and globals
	// depending on it from this provisional module; the real tree is retained
	// and compiled normally after staging resolves the count.
	deferredGlobals := make(map[string]bool)
	for _, raw := range root.Body {
		if declaration, ok := raw.(*parser.DeclarationNode); ok && s.hasPendingProvisionalSyntax(declaration) {
			deferredGlobals[declaration.Name] = true
		} else if alias, ok := raw.(*parser.TypeAliasNode); ok && s.hasPendingProvisionalSyntax(alias) {
			deferredGlobals[alias.Name] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, raw := range root.Body {
			if alias, ok := raw.(*parser.TypeAliasNode); ok && !deferredGlobals[alias.Name] && referencesDeferredType(alias.Type, deferredGlobals) {
				deferredGlobals[alias.Name] = true
				changed = true
				continue
			}
			declaration, ok := raw.(*parser.DeclarationNode)
			if !ok || deferredGlobals[declaration.Name] {
				continue
			}
			if referencesDeferredType(declaration.TypeNode, deferredGlobals) {
				deferredGlobals[declaration.Name] = true
				changed = true
				continue
			}
			references := make(map[string]bool)
			collectStageFunctionReferences(declaration.Value, references)
			for name := range references {
				if deferredGlobals[name] {
					deferredGlobals[declaration.Name] = true
					changed = true
					break
				}
			}
		}
	}
	stagedOwners := make(map[string]bool)
	for _, node := range root.Body {
		if alias, ok := node.(*parser.TypeAliasNode); ok && alias.Name != s.stagingAliasName && !s.spreadAliases[alias.Name] && !deferredGlobals[alias.Name] {
			stagedOwners[alias.Name] = true
		}
	}
	reachableFunctions := s.reachableStageFunctions(root, stagedOwners)
	// A provisional module can contain the roots of several source files.
	// Keep one module declaration at the front, even when later files have
	// imports that precede their own declaration in the combined body.
	for _, node := range root.Body {
		if module, ok := node.(*parser.ModuleNode); ok {
			copy := *module
			copy.Attributes = nil
			staged.Body = append(staged.Body, &copy)
			break
		}
	}
	for _, node := range root.Body {
		switch node := node.(type) {
		case *parser.WhenNode, *parser.CompilerDirectiveNode:
			continue
		case *parser.ImportNode:
			if s.environment != nil {
				staged.Body = append(staged.Body, node)
			}
		case *parser.ModuleNode:
			continue
		case *parser.FunctionDefNode:
			if !s.hasPendingProvisionalSyntax(node) && (reachableFunctions[node] || node.MethodOwner != "" && stagedOwners[node.MethodOwner] && !node.DeferredStage) {
				staged.Body = append(staged.Body, node)
			}
		case *parser.TypeAliasNode:
			if node.Name != s.stagingAliasName && !s.spreadAliases[node.Name] && !deferredGlobals[node.Name] {
				staged.Body = append(staged.Body, node)
			}
		case *parser.DeclarationNode:
			if deferredGlobals[node.Name] {
				continue
			}
			if strings.HasPrefix(node.Name, "__qk_stage_") {
				continue
			}
			if annotation, ok := node.TypeNode.(*parser.NamedTypeNode); ok {
				if call := s.typeCalls[annotation]; call != nil {
					if _, resolved := s.evaluated[call]; !resolved {
						continue
					}
				}
			}
			if _, deferred := s.deferredExpressions[node.Value]; deferred {
				if _, selected := s.unresolved[node.Value]; !selected {
					continue
				}
			}
			if !s.stageMinimal || node.Comptime {
				staged.Body = append(staged.Body, node)
			}
		default:
			staged.Body = append(staged.Body, node)
		}
	}

	names := make(map[parser.ExpressionNode]string, len(s.unresolved))
	existingValues := make(map[parser.ExpressionNode]string)
	for _, raw := range staged.Body {
		if declaration, ok := raw.(*parser.DeclarationNode); ok {
			existingValues[declaration.Value] = declaration.Name
		}
	}
	// Initializers execute in declaration order. Preserve the order in which
	// the staging traversal encountered these expressions.
	expressions := make([]parser.ExpressionNode, 0, len(s.unresolved))
	for expression := range s.unresolved {
		expressions = append(expressions, expression)
	}
	sort.Slice(expressions, func(i, j int) bool {
		return s.unresolved[expressions[i]] < s.unresolved[expressions[j]]
	})
	for _, expression := range expressions {
		if name := existingValues[expression]; name != "" {
			names[expression] = name
			continue
		}
		name := fmt.Sprintf("__qk_stage_%d", s.syntheticID)
		s.syntheticID++
		names[expression] = name
		operand := expression
		if prefixed, ok := expression.(*parser.CompileTimeExpressionNode); ok {
			operand = prefixed.Operand
		}
		operand = s.inlineStageExpression(parser.CloneSyntax(operand).(parser.ExpressionNode))
		var resultType parser.TypeNode
		if s.arrayLengthExpressions[expression] {
			resultType = &parser.NamedTypeNode{Name: "usz", Loc: expression.GetLoc()}
		}
		if s.statementExpressions[expression] {
			if block, ok := operand.(*parser.BlockNode); ok {
				// A block ending in a declaration or other statement has no result.
				if len(block.Body) == 0 {
					block.Expression = false
				} else if _, hasResult := block.Body[len(block.Body)-1].(parser.ExpressionNode); !hasResult {
					block.Expression = false
				}
			}
			resultType = &parser.NamedTypeNode{Name: "i32", Loc: expression.GetLoc()}
			operand = &parser.BlockNode{Body: []parser.Node{
				operand,
				&parser.IntegerLiteralNode{Value: "0", Loc: expression.GetLoc()},
			}, Expression: true, Loc: expression.GetLoc()}
		}
		staged.Body = append(staged.Body, &parser.DeclarationNode{
			Name: name, NameLoc: expression.GetLoc(), TypeNode: resultType, Value: operand,
			Comptime: true, Loc: expression.GetLoc(),
		})
	}
	staged = parser.CloneSyntax(staged).(*parser.RootNode)
	for _, node := range staged.Body {
		if _, function := node.(*parser.FunctionDefNode); !function {
			stripCompileTimeExpressions(reflect.ValueOf(node))
		}
	}

	modules, order, err := s.stageModules(staged, root)
	if err != nil {
		return err
	}
	analyser := sema.NewAnalyser()
	analyser.SetStaging(true)
	ConfigureDeferredStage(analyser, s.config, func(string) *StageEnvironment { return s.environment })
	compiled, compileErrors := CompileSelectedModules(modules, s.module, order, analyser)
	if len(compileErrors) != 0 {
		return compileErrors[0]
	}
	specializations, err := ExtractParameterizedSpecializations(compiled.IRModules, compiled.Templates, compiled.MethodTargets)
	if err != nil {
		return err
	}
	allIR := make([]*ir.Module, 0, len(order)+1)
	for _, name := range order {
		if moduleIR := compiled.IRModules[name]; moduleIR != nil {
			allIR = append(allIR, moduleIR)
		}
	}
	if specializations != nil {
		allIR = append(allIR, specializations)
	}
	evaluator := ir.NewEvaluatorForTarget(s.config.TargetTriple, allIR...)
	evaluator.TypeSatisfies = analyser.TypeSatisfies
	for _, module := range modules {
		for symbol, links := range module.CompileTimeForeignLinks {
			evaluator.ForeignLinks[symbol] = append(evaluator.ForeignLinks[symbol], links...)
		}
	}
	moduleIR := compiled.IRModules[s.module]
	if moduleIR.Initializer != "" {
		if _, err := evaluator.Run(moduleIR.Initializer); err != nil {
			var assertion *ir.CompileTimeAssertionError
			if errors.As(err, &assertion) {
				return shared.NewError(assertion.SourceLoc, "%s", assertion.Message)
			}
			var unavailable *ir.CompileTimeUnavailableError
			if errors.As(err, &unavailable) && unavailable.SourceLoc.FilePath != "" {
				return stageUnavailableDiagnostic(unavailable)
			}
			if len(names) == 1 {
				for expression := range names {
					return shared.NewError(expression.GetLoc(), err.Error())
				}
			}
			return err
		}
	}
	for expression, name := range names {
		value, ok := findEvaluatedGlobal(evaluator.Globals, name)
		if !ok {
			return shared.NewError(expression.GetLoc(), "compile-time expression did not produce a value")
		}
		stagedValue, err := stageValueFromIR(value)
		if err != nil {
			return shared.NewError(expression.GetLoc(), "%s", err)
		}
		stagedValue.backingKey = fmt.Sprintf("%s:%d", expression.GetLoc().FilePath, expression.GetLoc().Offset)
		s.evaluated[expression] = stagedValue
	}
	for _, raw := range root.Body {
		declaration, ok := raw.(*parser.DeclarationNode)
		if !ok || !declaration.Comptime {
			continue
		}
		if value, ok := findEvaluatedGlobal(evaluator.Globals, declaration.Name); ok {
			stagedValue, err := stageValueFromIR(value)
			if err != nil {
				return shared.NewError(declaration.Value.GetLoc(), "%s", err)
			}
			stagedValue.backingKey = fmt.Sprintf("%s:%d", declaration.Value.GetLoc().FilePath, declaration.Value.GetLoc().Offset)
			s.bindings[declaration.Name] = stagedValue
			s.evaluated[declaration.Value] = stagedValue
		}
	}
	return nil
}

// hasPendingProvisionalSyntax walks syntax only; semantic objects and source
// locations are not part of the provisional expression tree.
func (s *stageSelector) hasPendingProvisionalSyntax(node parser.Node) bool {
	pendingExpressions := s.unresolved
	if s.provisionalPending != nil {
		pendingExpressions = s.provisionalPending
	}
	return walkProvisionalSyntax(node, func(node parser.Node) bool {
		if literal, ok := node.(*parser.SliceLiteralNode); ok && literal.RepeatAmount != nil {
			if _, pending := pendingExpressions[literal.RepeatAmount]; pending {
				return true
			}
		}
		if array, ok := node.(*parser.ArrayTypeNode); ok && s.arrayLengthExpressions[array.Length] {
			_, pending := pendingExpressions[array.Length]
			return pending
		}
		return false
	})
}

func referencesDeferredType(node parser.Node, deferred map[string]bool) bool {
	return walkProvisionalSyntax(node, func(node parser.Node) bool {
		name, ok := node.(*parser.NamedTypeNode)
		return ok && name.ModName == "" && deferred[name.Name]
	})
}

func walkProvisionalSyntax(node parser.Node, matches func(parser.Node) bool) bool {
	var walk func(reflect.Value) bool
	walk = func(value reflect.Value) bool {
		if !value.IsValid() {
			return false
		}
		if value.Kind() == reflect.Interface {
			return !value.IsNil() && walk(value.Elem())
		}
		if value.Kind() == reflect.Pointer {
			if value.IsNil() {
				return false
			}
			if syntax, ok := value.Interface().(parser.Node); ok && matches(syntax) {
				return true
			}
			if value.Elem().Type().PkgPath() != "github.com/marzeq/qk/parser" {
				return false
			}
			return walk(value.Elem())
		}
		switch value.Kind() {
		case reflect.Struct:
			if value.Type().PkgPath() != "github.com/marzeq/qk/parser" &&
				!(value.Type().PkgPath() == "github.com/marzeq/qk/shared" && strings.HasPrefix(value.Type().Name(), "Pair[")) {
				return false
			}
			for i := 0; i < value.NumField(); i++ {
				if value.Field(i).CanInterface() && walk(value.Field(i)) {
					return true
				}
			}
		case reflect.Slice:
			for i := 0; i < value.Len(); i++ {
				if walk(value.Index(i)) {
					return true
				}
			}
		}
		return false
	}
	return walk(reflect.ValueOf(node))
}

// The provisional frontend evaluates the operand normally. The source tree
// keeps the prefix node until its result can be substituted in the next pass.
func stripCompileTimeExpressions(value reflect.Value) {
	if !value.IsValid() {
		return
	}
	if value.Kind() == reflect.Interface {
		if value.IsNil() {
			return
		}
		if expression, ok := value.Interface().(*parser.CompileTimeExpressionNode); ok {
			value.Set(reflect.ValueOf(expression.Operand))
		}
		stripCompileTimeExpressions(value.Elem())
		return
	}
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			stripCompileTimeExpressions(value.Elem())
		}
	case reflect.Struct:
		for index := 0; index < value.NumField(); index++ {
			stripCompileTimeExpressions(value.Field(index))
		}
	case reflect.Slice:
		for index := 0; index < value.Len(); index++ {
			stripCompileTimeExpressions(value.Index(index))
		}
	}
}

func stageUnavailableDiagnostic(unavailable *ir.CompileTimeUnavailableError) error {
	if len(unavailable.CallStack) == 0 {
		return shared.NewError(unavailable.SourceLoc, unavailable.Error())
	}
	root := unavailable.CallStack[len(unavailable.CallStack)-1]
	cause := ir.SourceOrigin{Name: unavailable.SourceName, Loc: unavailable.SourceLoc}
	if cause.Loc.FilePath != root.Loc.FilePath {
		for _, call := range unavailable.CallStack[:len(unavailable.CallStack)-1] {
			if call.Loc.FilePath == root.Loc.FilePath {
				cause = call
				break
			}
		}
	}
	if sameStageLocation(root.Loc, cause.Loc) {
		return shared.NewError(cause.Loc, "%s", unavailable.Error())
	}
	return shared.NewError(root.Loc, "%s cannot be evaluated at compile time", root.Name).
		WithNote(cause.Loc, "evaluation reaches %s", unavailable.Error())
}

func sameStageLocation(left, right shared.Location) bool {
	return left.FilePath == right.FilePath && left.Offset == right.Offset && left.EndOffset == right.EndOffset
}

func (s *stageSelector) stageModules(staged, source *parser.RootNode) (map[string]*ModuleInfo, []string, error) {
	modules := make(map[string]*ModuleInfo)
	var order []string
	if s.environment != nil {
		for _, name := range s.environment.Order {
			if name == s.module {
				break
			}
			dependency := s.environment.Modules[name]
			if dependency == nil {
				continue
			}
			modules[name] = &ModuleInfo{
				Path: name, Name: dependency.Name,
				Imports:                 append([]string(nil), dependency.Imports...),
				Root:                    parser.CloneSyntax(dependency.Root).(*parser.RootNode),
				CompileTimeForeignLinks: dependency.CompileTimeForeignLinks,
				TrustedStandardLibrary:  dependency.TrustedStandardLibrary,
			}
			order = append(order, name)
		}
	}
	trusted := s.environment != nil && s.environment.TrustedStandardLibrary
	currentRoot := parser.CloneSyntax(staged).(*parser.RootNode)
	partial, err := CollectModuleInfo(currentRoot, trusted)
	if err != nil {
		return nil, nil, err
	}
	modules[s.module] = &ModuleInfo{
		Path: s.module, Name: partial.Name, Imports: partial.Imports, Root: currentRoot,
		CompileTimeForeignLinks: make(map[string][]attributes.Link),
		TrustedStandardLibrary:  trusted,
	}
	// Selection combines a package's files, so each module declaration starts
	// another file's link metadata and foreign declarations.
	var fileRoot *parser.RootNode
	collectFileLinks := func() error {
		if fileRoot == nil {
			return nil
		}
		linkSource, err := CollectModuleInfo(fileRoot, trusted)
		if err != nil {
			return err
		}
		collectCompileTimeForeignLinks(modules[s.module].CompileTimeForeignLinks, linkSource)
		return nil
	}
	for _, node := range source.Body {
		if _, isModule := node.(*parser.ModuleNode); isModule {
			if err := collectFileLinks(); err != nil {
				return nil, nil, err
			}
			fileRoot = &parser.RootNode{Loc: source.Loc}
		}
		if fileRoot == nil {
			return nil, nil, fmt.Errorf("module declaration must be first statement")
		}
		fileRoot.Body = append(fileRoot.Body, node)
	}
	if fileRoot == nil {
		return nil, nil, fmt.Errorf("module declaration is missing or empty")
	}
	if err := collectFileLinks(); err != nil {
		return nil, nil, err
	}
	order = append(order, s.module)
	return modules, order, nil
}

func (s *stageSelector) reachableStageFunctions(root *parser.RootNode, stagedOwners map[string]bool) map[*parser.FunctionDefNode]bool {
	definitions := make(map[string][]*parser.FunctionDefNode)
	for _, node := range root.Body {
		if function, ok := node.(*parser.FunctionDefNode); ok {
			definitions[function.Name] = append(definitions[function.Name], function)
		}
	}
	names := make(map[string]bool)
	for expression := range s.unresolved {
		collectStageFunctionReferences(expression, names)
	}
	// Provisional analysis includes methods of staged types. Their bodies can
	// call package functions even when the original expression names only the
	// method, as with Type.load() calling a local helper.
	for _, node := range root.Body {
		function, ok := node.(*parser.FunctionDefNode)
		if ok && function.MethodOwner != "" && stagedOwners[function.MethodOwner] && !function.DeferredStage {
			collectStageFunctionReferences(function.Body, names)
		}
	}
	result := make(map[*parser.FunctionDefNode]bool)
	for progress := true; progress; {
		progress = false
		for name := range names {
			for _, function := range definitions[name] {
				if result[function] {
					continue
				}
				result[function] = true
				collectStageFunctionReferences(function.Body, names)
				progress = true
			}
		}
	}
	return result
}

func collectStageFunctionReferences(node parser.Node, names map[string]bool) {
	if node == nil {
		return
	}
	switch node := node.(type) {
	case *parser.CompileTimeExpressionNode:
		collectStageFunctionReferences(node.Operand, names)
	case *parser.IdentifierNode:
		if node.Module == "" {
			names[node.Name] = true
		}
	case *parser.FunctionCallNode:
		collectStageFunctionReferences(node.Callee, names)
		for _, argument := range node.Args {
			collectStageFunctionReferences(argument, names)
		}
	case *parser.BlockNode:
		for _, child := range node.Body {
			collectStageFunctionReferences(child, names)
		}
	case *parser.DeclarationNode:
		collectStageFunctionReferences(node.Value, names)
	case *parser.MultiDeclarationNode:
		collectStageFunctionReferences(node.Value, names)
	case *parser.AssignmentNode:
		collectStageFunctionReferences(node.Value, names)
	case *parser.ControlKeywordNode:
		collectStageFunctionReferences(node.ReturnValue, names)
		for _, value := range node.ReturnValues {
			collectStageFunctionReferences(value, names)
		}
	case *parser.DeferNode:
		collectStageFunctionReferences(node.Action, names)
	case *parser.IfNode:
		collectStageFunctionReferences(node.IfBranch.Condition, names)
		collectStageFunctionReferences(node.IfBranch.Node, names)
		for _, branch := range node.ElseIfBranches {
			collectStageFunctionReferences(branch.Condition, names)
			collectStageFunctionReferences(branch.Node, names)
		}
		if node.ElseBranch != nil {
			collectStageFunctionReferences(node.ElseBranch, names)
		}
	case *parser.WhenNode:
		for _, branch := range node.Branches {
			collectStageFunctionReferences(branch.Condition, names)
			collectStageFunctionReferences(branch.Value, names)
			for _, child := range branch.Body {
				collectStageFunctionReferences(child, names)
			}
		}
		collectStageFunctionReferences(node.ElseValue, names)
		for _, child := range node.ElseBody {
			collectStageFunctionReferences(child, names)
		}
	case *parser.ForNode:
		for _, child := range node.ExprsOrStmts {
			collectStageFunctionReferences(child, names)
		}
		collectStageFunctionReferences(node.Body, names)
	case *parser.RangeForNode:
		collectStageFunctionReferences(node.Start, names)
		collectStageFunctionReferences(node.End, names)
		collectStageFunctionReferences(node.Body, names)
	case *parser.ForEachNode:
		collectStageFunctionReferences(node.Iterable, names)
		collectStageFunctionReferences(node.Body, names)
	case *parser.MatchNode:
		for _, subject := range node.Subjects {
			collectStageFunctionReferences(subject, names)
		}
		for _, arm := range node.Arms {
			collectStageFunctionReferences(arm.Guard, names)
			collectStageFunctionReferences(arm.Body, names)
		}
	case *parser.UnaryOpNode:
		collectStageFunctionReferences(node.Operand, names)
	case *parser.BinaryOpNode:
		collectStageFunctionReferences(node.Operand1, names)
		collectStageFunctionReferences(node.Operand2, names)
	case *parser.IndexExprNode:
		collectStageFunctionReferences(node.Subject, names)
		collectStageFunctionReferences(node.Index, names)
	case *parser.SliceExprNode:
		collectStageFunctionReferences(node.Subject, names)
		collectStageFunctionReferences(node.Start, names)
		collectStageFunctionReferences(node.End, names)
	case *parser.CastNode:
		collectStageFunctionReferences(node.Operand, names)
	case *parser.EmbedNode:
		collectStageFunctionReferences(node.PathExpr, names)
	case *parser.StructLiteralNode:
		for _, field := range node.Fields {
			collectStageFunctionReferences(field.R, names)
		}
	case *parser.SliceLiteralNode:
		for _, element := range node.Elements {
			collectStageFunctionReferences(element, names)
		}
		collectStageFunctionReferences(node.RepeatValue, names)
		collectStageFunctionReferences(node.RepeatAmount, names)
	}
}

func findEvaluatedGlobal(globals map[string]ir.EvalValue, sourceName string) (ir.EvalValue, bool) {
	suffix := "_global_" + sourceName
	for name, value := range globals {
		if strings.HasSuffix(name, suffix) {
			return value, true
		}
	}
	return ir.EvalValue{}, false
}

func stageValueFromIR(value ir.EvalValue) (stageValue, error) {
	if value.Type != nil && types.Underlying(value.Type).Equals(types.PrimitiveVoid) {
		return stageValue{kind: stageVoid, typ: types.PrimitiveVoid}, nil
	}
	if slice, ok := types.Underlying(value.Type).(types.SliceType); ok {
		if element, ok := slice.Base.(types.DefinedType); ok && element.Module == "core.types" && element.Name == "FieldSpec" {
			return stageValue{kind: stageFields, irValue: value, typ: value.Type}, nil
		}
		if stageTypeContainsPointer(slice.Base) {
			return stageValue{}, fmt.Errorf("compile-time result of type %s contains pointer indirection and cannot be copied into runtime data", value.Type)
		}
		elements, err := value.SliceElements()
		if err != nil {
			return stageValue{}, err
		}
		staticElements := make([]parser.StaticValue, len(elements))
		for i, element := range elements {
			staticElements[i], err = staticValueFromIR(element, slice.Base)
			if err != nil {
				return stageValue{}, err
			}
		}
		return stageValue{kind: stageSlice, typ: value.Type, elements: staticElements}, nil
	}
	if stageTypeContainsPointer(value.Type) {
		return stageValue{}, fmt.Errorf("compile-time result of type %s contains pointer indirection and cannot be copied into runtime data", value.Type)
	}
	if value.TypeValue != nil {
		return stageValue{kind: stageType, typeValue: value.TypeValue, typ: types.MetaType{}}, nil
	}
	if value.Float != nil {
		return stageValue{kind: stageFloat, floating: strconv.FormatFloat(*value.Float, 'g', -1, 64), typ: value.Type}, nil
	}
	if value.Integer != nil {
		return stageValue{kind: stageInteger, integer: new(big.Int).Set(value.Integer), typ: value.Type}, nil
	}
	if value.Type != nil && types.Underlying(value.Type).Equals(types.PrimitiveBool) {
		return stageValue{kind: stageBool, boolean: value.Boolean, typ: value.Type}, nil
	}
	return stageValue{}, fmt.Errorf("compile-time result of type %s cannot yet be copied into runtime data", value.Type)
}

func staticValueFromIR(value ir.EvalValue, typ types.Type) (parser.StaticValue, error) {
	result := parser.StaticValue{ResolvedType: &parser.ResolvedTypeNode{Value: typ}}
	if value.Integer != nil {
		result.Integer = value.Integer.String()
		return result, nil
	}
	if value.Float != nil {
		result.Float = strconv.FormatFloat(*value.Float, 'g', -1, 64)
		return result, nil
	}
	if types.Underlying(typ).Equals(types.PrimitiveBool) {
		result.Boolean = value.Boolean
		return result, nil
	}
	switch types.Underlying(typ).(type) {
	case types.ArrayType, types.StructType:
		result.Fields = make([]parser.StaticValue, len(value.Aggregate))
		for i, field := range value.Aggregate {
			if field.Type == nil {
				return parser.StaticValue{}, fmt.Errorf("compile-time aggregate field is unavailable")
			}
			var err error
			result.Fields[i], err = staticValueFromIR(field, field.Type)
			if err != nil {
				return parser.StaticValue{}, err
			}
		}
		return result, nil
	}
	return parser.StaticValue{}, fmt.Errorf("compile-time value of type %s cannot yet be copied into runtime data", typ)
}

func stageTypeContainsPointer(typ types.Type) bool {
	switch value := types.Underlying(typ).(type) {
	case types.PointerType, types.SliceType, types.TraitPointerType:
		return true
	case types.ArrayType:
		return stageTypeContainsPointer(value.Base)
	case types.StructType:
		for _, field := range value.Fields {
			if stageTypeContainsPointer(field.R) {
				return true
			}
		}
	case types.UnionType:
		for _, field := range value.Fields {
			if stageTypeContainsPointer(field.R) {
				return true
			}
		}
	case types.MultipleReturnType:
		for _, item := range value.Types {
			if stageTypeContainsPointer(item) {
				return true
			}
		}
	}
	return false
}
