package parser

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/dop251/goja/ast"
	jsparser "github.com/dop251/goja/parser"
	"github.com/dop251/goja/token"
	"yreader/backend/internal/engine/sandbox"
)

const jsSlotName = "__yl_reader_rule_data"

func jsTemplateMigration() error {
	return fmt.Errorf("%w: unsupported JavaScript data template position; use the result or a bound variable instead", sandbox.ErrUnsupportedRule)
}

func jsTemplateExpr(script string) (ast.Expression, error) {
	p, err := jsparser.ParseFile(nil, "rule", script, 0, jsparser.WithDisableSourceMaps)
	if err != nil || len(p.Body) != 1 {
		return nil, jsTemplateMigration()
	}
	stmt, ok := p.Body[0].(*ast.ExpressionStatement)
	if !ok {
		return nil, jsTemplateMigration()
	}
	return stmt.Expression, nil
}

// Goja establishes lexical context. Of its expression forms, only ordinary
// string values in a standalone expression or a + expression are currently
// admitted as legacy slots. Keys, regexes, comments and program positions do
// not become data slots just because their source contains quotes.
func jsTemplateStrings(expr ast.Expression, out *[]*ast.StringLiteral, depth int) error {
	if depth > 64 {
		return jsTemplateMigration()
	}
	switch x := expr.(type) {
	case *ast.StringLiteral:
		*out = append(*out, x)
	case *ast.Identifier, *ast.NumberLiteral, *ast.BooleanLiteral:
	case *ast.BinaryExpression:
		if x.Operator != token.PLUS {
			return jsTemplateMigration()
		}
		if err := jsTemplateStrings(x.Left, out, depth+1); err != nil {
			return err
		}
		return jsTemplateStrings(x.Right, out, depth+1)
	default:
		return jsTemplateMigration()
	}
	return nil
}

type jsDataSlot struct {
	parts []string
	exprs []string
}

// planJSDataSlots consumes only author source. Even the shape and slot
// indices of the rewritten program are independent of the incoming data.
func planJSDataSlots(script string) (string, []jsDataSlot, error) {
	if getPattern.MatchString(script) {
		return "", nil, jsTemplateMigration()
	}
	if !strings.Contains(script, "{{") {
		return script, nil, nil
	}
	if len(script) > 64<<10 || strings.Contains(script, jsSlotName) {
		return "", nil, jsTemplateMigration()
	}
	matches := tmplPattern.FindAllStringSubmatchIndex(script, 65)
	if len(matches) == 0 || len(matches) > 64 {
		return "", nil, jsTemplateMigration()
	}
	masked := []byte(script)
	for _, m := range matches {
		// Mask only fixed author text and preserve original byte positions.
		for at := m[0]; at < m[1]; at++ {
			masked[at] = 'x'
		}
	}
	if strings.Contains(string(masked), "{{") {
		return "", nil, jsTemplateMigration()
	}
	expr, err := jsTemplateExpr(string(masked))
	if err != nil {
		return "", nil, err
	}
	var literals []*ast.StringLiteral
	if err := jsTemplateStrings(expr, &literals, 0); err != nil {
		return "", nil, err
	}

	var slots []jsDataSlot
	var program strings.Builder
	last, match := 0, 0
	for _, lit := range literals {
		start, end := int(lit.Idx0())-1, int(lit.Idx1())-1
		if start < last || end > len(script) || end-start < 2 {
			return "", nil, jsTemplateMigration()
		}
		if match == len(matches) || matches[match][0] >= end-1 {
			continue
		}
		quote := script[start]
		if quote != '\'' && quote != '"' {
			return "", nil, jsTemplateMigration()
		}
		slot := jsDataSlot{}
		cursor := start + 1
		decode := func(raw string) (string, error) {
			x, err := jsTemplateExpr(string(quote) + raw + string(quote))
			s, ok := x.(*ast.StringLiteral)
			if err != nil || !ok || len(s.Literal) != len(raw)+2 {
				return "", jsTemplateMigration()
			}
			return s.Value.String(), nil
		}
		for match < len(matches) && matches[match][0] < end-1 {
			m := matches[match]
			if m[0] < cursor || m[1] > end-1 || strings.Contains(script[m[2]:m[3]], "{{") {
				return "", nil, jsTemplateMigration()
			}
			text, err := decode(script[cursor:m[0]])
			if err != nil {
				return "", nil, err
			}
			slot.parts = append(slot.parts, text)
			slot.exprs = append(slot.exprs, script[m[2]:m[3]])
			cursor = m[1]
			match++
		}
		text, err := decode(script[cursor : end-1])
		if err != nil {
			return "", nil, err
		}
		slot.parts = append(slot.parts, text)
		program.WriteString(script[last:start])
		program.WriteString("(" + jsSlotName + "[" + strconv.Itoa(len(slots)) + "])")
		last = end
		slots = append(slots, slot)
	}
	if match != len(matches) {
		return "", nil, jsTemplateMigration()
	}
	program.WriteString(script[last:])
	if _, err := jsTemplateExpr(program.String()); err != nil {
		return "", nil, err
	}
	return program.String(), slots, nil
}

func (e *Engine) bindJSDataSlots(ctx context.Context, script, content string, input any) (string, map[string]any, error) {
	program, slots, err := planJSDataSlots(script)
	if err != nil {
		return "", nil, err
	}
	vars := e.stepVariables(input)
	if len(slots) == 0 {
		return program, vars, nil
	}
	values := make([]any, 0, len(slots))
	remaining := maxMakeUpOutputBytes
	for _, slot := range slots {
		var out strings.Builder
		write := func(value string) bool {
			if len(value) > remaining {
				return false
			}
			remaining -= len(value)
			out.WriteString(value)
			return true
		}
		for i, expr := range slot.exprs {
			if err := ctx.Err(); err != nil {
				return "", nil, err
			}
			val, err := e.evalTemplate(ctx, expr, content)
			if err != nil {
				return "", nil, err
			}
			if !write(slot.parts[i]) || !write(val) {
				return "", nil, sandbox.ErrRuleExecution
			}
		}
		if !write(slot.parts[len(slot.parts)-1]) {
			return "", nil, sandbox.ErrRuleExecution
		}
		values = append(values, out.String())
	}
	vars[jsSlotName] = values
	return program, vars, nil
}
