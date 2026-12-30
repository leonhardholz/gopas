package check

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
)

// The generator puts every operation in parentheses, because it does not know
// where the text goes. dropParens removes those that Go does not need from
// the source of a file. (*p).x and (*p)[i] become p.x and p[i].
func dropParens(src string) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", src, parser.SkipObjectResolution)
	if err != nil {
		return src, err
	}
	d := parenDropper{at: func(p token.Pos) int { return fset.Position(p).Offset }, methods: map[*ast.SelectorExpr]bool{}}
	ast.Inspect(f, d.visit)
	sort.Ints(d.drop)
	out := make([]byte, 0, len(src))
	from := 0
	for _, i := range d.drop {
		out = append(out, src[from:i]...)
		from = i + 1
	}
	return string(append(out, src[from:]...)), nil
}

type parenDropper struct {
	at   func(token.Pos) int
	drop []int // the offsets of the bytes to remove
	// methods are the selectors that are called.
	methods map[*ast.SelectorExpr]bool
}

// visit looks at the expressions directly in n. The function that is called
// keeps its parentheses, because it can be a type.
func (d *parenDropper) visit(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.BinaryExpr:
		prec := n.Op.Precedence()
		d.operand(n.X, func(x ast.Expr) bool {
			b, ok := x.(*ast.BinaryExpr)
			return !ok || b.Op.Precedence() >= prec
		})
		d.operand(n.Y, func(x ast.Expr) bool {
			b, ok := x.(*ast.BinaryExpr)
			return ok && b.Op.Precedence() > prec || primary(x)
		})
	case *ast.UnaryExpr:
		d.operand(n.X, func(x ast.Expr) bool {
			_, star := x.(*ast.StarExpr)
			return primary(x) || star && n.Op == token.AND
		})
	case *ast.StarExpr:
		d.operand(n.X, primary)
	case *ast.SelectorExpr:
		d.base(n.X, !d.methods[n])
	case *ast.IndexExpr:
		d.base(n.X, true)
		d.enclosed(n.Index)
	case *ast.SliceExpr:
		d.base(n.X, true)
		d.enclosed(n.Low, n.High)
	case *ast.CallExpr:
		if s, ok := n.Fun.(*ast.SelectorExpr); ok {
			d.methods[s] = true
		}
		d.enclosed(n.Args...)
	case *ast.CompositeLit:
		d.enclosed(n.Elts...)
	case *ast.AssignStmt:
		d.free(n.Lhs...)
		d.free(n.Rhs...)
	case *ast.ValueSpec:
		d.free(n.Values...)
	case *ast.ReturnStmt:
		d.free(n.Results...)
	case *ast.CaseClause:
		d.free(n.List...)
	case *ast.IncDecStmt:
		d.free(n.X)
	case *ast.IfStmt:
		d.free(n.Cond)
	case *ast.ForStmt:
		d.free(n.Cond)
	case *ast.SwitchStmt:
		d.free(n.Tag)
	}
	return true
}

func (d *parenDropper) remove(p *ast.ParenExpr) {
	d.drop = append(d.drop, d.at(p.Lparen), d.at(p.Rparen))
}

// inner removes all parentheses around e but the outer ones.
func (d *parenDropper) inner(e ast.Expr) (outer *ast.ParenExpr, x ast.Expr) {
	outer, ok := e.(*ast.ParenExpr)
	if !ok {
		return nil, e
	}
	x = outer.X
	for {
		p, ok := x.(*ast.ParenExpr)
		if !ok {
			return outer, x
		}
		d.remove(p)
		x = p.X
	}
}

func (d *parenDropper) operand(e ast.Expr, ok func(ast.Expr) bool) {
	if outer, x := d.inner(e); outer != nil && ok(x) && !openLit(x) {
		d.remove(outer)
	}
}

// free is for an expression that ends where its statement does or at a comma.
func (d *parenDropper) free(list ...ast.Expr) {
	for _, e := range list {
		d.operand(e, func(ast.Expr) bool { return true })
	}
}

// enclosed is for an expression in the brackets of its parent.
func (d *parenDropper) enclosed(list ...ast.Expr) {
	for _, e := range list {
		if outer, _ := d.inner(e); outer != nil {
			d.remove(outer)
		}
	}
}

// base is for what a field, an index or a slice is taken of. With follow, Go
// follows one pointer there by itself. It does not for a method when the
// pointer type has a name.
func (d *parenDropper) base(e ast.Expr, follow bool) {
	outer, x := d.inner(e)
	if outer == nil || openLit(x) {
		return
	}
	if primary(x) {
		d.remove(outer)
		return
	}
	if star, ok := x.(*ast.StarExpr); ok && follow {
		_, held := star.X.(*ast.ParenExpr)
		_, twice := unparenGo(star.X).(*ast.StarExpr)
		if primary(unparenGo(star.X)) || held && twice {
			d.remove(outer)
			d.drop = append(d.drop, d.at(star.Star))
		}
	}
}

func unparenGo(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func primary(e ast.Expr) bool {
	switch e.(type) {
	case *ast.Ident, *ast.BasicLit, *ast.CallExpr, *ast.SelectorExpr, *ast.IndexExpr, *ast.SliceExpr:
		return true
	}
	return false
}

// openLit reports a composite literal outside of any brackets in e. Without
// parentheses Go would take its brace for the block of an if statement.
func openLit(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.CompositeLit:
			found = true
		case *ast.CallExpr:
			return false
		}
		return !found
	})
	return found
}
