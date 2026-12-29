package check

import "github.com/leonhardholz/gopas/internal/ast"

// noteConfCopy decides whether the conformant value parameters of r are
// copied. Such a parameter is a pointer to the first element, so without a
// copy it changes together with the actual parameter. The copy is left out
// only when r is confined, because then nothing can change the actual.
func (g *gen) noteConfCopy(r ast.Routine) {
	o := g.c.sigOf[r]
	if o == nil || !g.c.bodyOf[r] {
		return
	}
	if g.copyOf == nil {
		g.copyOf = map[*parm]bool{}
	}
	for _, p := range o.params {
		if p.schema == nil || p.kind != parmValue {
			continue
		}
		if _, ok := g.copyOf[p]; !ok {
			g.copyOf[p] = !g.confined(o)
		}
	}
}

// copies reports that p is a conformant value parameter that is copied.
// Anything not proved unnecessary is copied.
func (g *gen) copies(p *parm) bool {
	if p == nil || p.schema == nil || p.kind != parmValue {
		return false
	}
	need, ok := g.copyOf[p]
	return need || !ok
}

// confined reports that o changes no variable but its own, and calls only
// routines that are confined too. Whatever is not known here is not confined,
// so a missed case costs a copy and not a wrong result.
func (g *gen) confined(o *obj) bool {
	w := confine{g: g, seen: map[*obj]bool{}}
	return w.routine(o)
}

type confine struct {
	g    *gen
	root *obj // the routine whose variables may change
	seen map[*obj]bool
}

// routine checks o and the routines inside it. One that is being checked
// already counts as confined, and its own check decides.
func (w confine) routine(o *obj) bool {
	if w.seen[o] {
		return true
	}
	w.seen[o] = true
	r := w.g.bodies[o]
	if r == nil {
		// A procedural parameter can stand for any routine.
		return false
	}
	w.root = o
	return w.body(r)
}

func (w confine) body(r ast.Routine) bool {
	var stmts []ast.Stmt
	switch r := r.(type) {
	case *ast.Proc:
		stmts = r.Body
	case *ast.Func:
		stmts = r.Body
	default:
		return false
	}
	for _, n := range nestedRoutines(r) {
		if w.g.c.bodyOf[n] && !w.body(n) {
			return false
		}
	}
	return w.stmts(stmts)
}

func (w confine) stmts(list []ast.Stmt) bool {
	for _, s := range list {
		if !w.stmt(s) {
			return false
		}
	}
	return true
}

func (w confine) stmt(s ast.Stmt) bool {
	switch s := s.(type) {
	case nil, *ast.Goto:
		return true
	case *ast.Labeled:
		return w.stmt(s.Stmt)
	case *ast.Assign:
		return w.target(s.Left) && w.exprs(s.Left, s.Value)
	case *ast.Call:
		return w.call(w.g.c.callOf[s], s.Args)
	case *ast.Read:
		if o := w.g.c.callOf[s]; o != nil {
			return w.call(o, s.Vars)
		}
		for i, v := range s.Vars {
			if i == 0 && w.text(v) {
				continue
			}
			if !w.target(v) {
				return false
			}
		}
		return w.exprs(s.Vars...)
	case *ast.Write:
		var args []ast.Expr
		for _, a := range s.Args {
			args = append(args, a.Value, a.Width, a.Frac)
		}
		if o := w.g.c.callOf[s]; o != nil && o.predef == "" {
			return w.call(o, args)
		}
		// Only a file that is not a text file has a buffer variable that can
		// be the actual parameter.
		if len(args) > 0 && isFile(w.g.op(args[0]).typ) && !w.fileTarget(args[0]) {
			return false
		}
		return w.exprs(args...)
	case *ast.Compound:
		return w.stmts(s.Body)
	case *ast.If:
		return w.exprs(s.Cond) && w.stmt(s.Then) && w.stmt(s.Else)
	case *ast.While:
		return w.exprs(s.Cond) && w.stmt(s.Body)
	case *ast.Repeat:
		return w.stmts(s.Body) && w.exprs(s.Cond)
	case *ast.For:
		// The control variable is a local of the routine with the loop.
		return w.exprs(s.From, s.To) && w.stmt(s.Body)
	case *ast.Case:
		for _, arm := range s.Arms {
			if !w.stmt(arm.Stmt) {
				return false
			}
		}
		return w.exprs(s.Expr)
	case *ast.With:
		return w.exprs(s.Recs...) && w.stmt(s.Body)
	default:
		return false
	}
}

// exprs reports that the calls in list are confined.
func (w confine) exprs(list ...ast.Expr) bool {
	for _, e := range list {
		if !w.expr(e) {
			return false
		}
	}
	return true
}

func (w confine) expr(e ast.Expr) bool {
	switch e := e.(type) {
	case nil, *ast.Int, *ast.Real, *ast.Str, *ast.Nil:
		return true
	case *ast.Name:
		// A function without parameters is called by its name alone.
		op := w.g.op(e)
		if op.obj != nil && op.obj.kind == kindFunc && !op.fn {
			return w.call(op.obj, nil)
		}
		return true
	case *ast.CallExpr:
		return w.call(w.g.c.callOf[e], e.Args)
	case *ast.Paren:
		return w.expr(e.X)
	case *ast.Unary:
		return w.expr(e.X)
	case *ast.Binary:
		return w.exprs(e.Left, e.Right)
	case *ast.Indexed:
		return w.expr(e.Base) && w.exprs(e.Indexes...)
	case *ast.Select:
		return w.expr(e.Base)
	case *ast.Deref:
		return w.expr(e.Base)
	case *ast.SetLit:
		for _, el := range e.Elems {
			if !w.exprs(el.Low, el.High) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (w confine) call(o *obj, args []ast.Expr) bool {
	if o == nil || !w.exprs(args...) {
		return false
	}
	if o.predef == "" {
		// A routine inside the root is checked with it.
		return ownedBy(w.root, o) && !o.param || w.routine(o)
	}
	switch o.predef {
	case "pack":
		return len(args) == 3 && w.target(args[2])
	case "unpack":
		return len(args) == 3 && w.target(args[1])
	case "new", "dispose":
		return len(args) > 0 && w.target(args[0])
	case "rewrite", "reset", "get", "put":
		return len(args) > 0 && w.fileTarget(args[0])
	default:
		return true
	}
}

func (w confine) text(e ast.Expr) bool {
	_, ok := w.g.op(e).typ.(textType)
	return ok
}

func (w confine) fileTarget(e ast.Expr) bool {
	return w.text(e) || w.target(e)
}

// target reports that e designates a variable of the root routine. What a
// pointer or a variable parameter designates can belong to anyone, and a
// conformant array can be the actual parameter itself.
func (w confine) target(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Name:
		op := w.g.op(e)
		o := op.obj
		switch {
		case op.fn:
			return true
		case o == nil || o.kind != kindVar:
			return false
		case o.withBase != nil:
			return w.target(o.withBase)
		}
		return !o.byRef && o.schema == nil && ownedBy(w.root, o)
	case *ast.Indexed:
		return w.target(e.Base)
	case *ast.Select:
		return w.target(e.Base)
	default:
		return false
	}
}
