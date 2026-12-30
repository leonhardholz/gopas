package ast

// Inner is the statements directly inside s. An empty one is nil.
func Inner(s Stmt) []Stmt {
	switch s := s.(type) {
	case *Labeled:
		return []Stmt{s.Stmt}
	case *Compound:
		return s.Body
	case *If:
		return []Stmt{s.Then, s.Else}
	case *While:
		return []Stmt{s.Body}
	case *Repeat:
		return s.Body
	case *For:
		return []Stmt{s.Body}
	case *With:
		return []Stmt{s.Body}
	case *Case:
		var out []Stmt
		for _, arm := range s.Arms {
			out = append(out, arm.Stmt)
		}
		return out
	}
	return nil
}

// Exprs is the expressions directly in s. One that is missing is nil.
func Exprs(s Stmt) []Expr {
	switch s := s.(type) {
	case *Assign:
		return []Expr{s.Left, s.Value}
	case *Call:
		return s.Args
	case *Read:
		return s.Vars
	case *Write:
		var out []Expr
		for _, a := range s.Args {
			out = append(out, a.Value, a.Width, a.Frac)
		}
		return out
	case *If:
		return []Expr{s.Cond}
	case *While:
		return []Expr{s.Cond}
	case *Repeat:
		return []Expr{s.Cond}
	case *For:
		return []Expr{s.From, s.To}
	case *With:
		return s.Recs
	case *Case:
		return []Expr{s.Expr}
	}
	return nil
}

// Operands is the expressions directly in e. One that is missing is nil.
func Operands(e Expr) []Expr {
	switch e := e.(type) {
	case *CallExpr:
		return e.Args
	case *Paren:
		return []Expr{e.X}
	case *Unary:
		return []Expr{e.X}
	case *Binary:
		return []Expr{e.Left, e.Right}
	case *Indexed:
		return append([]Expr{e.Base}, e.Indexes...)
	case *Select:
		return []Expr{e.Base}
	case *Deref:
		return []Expr{e.Base}
	case *SetLit:
		var out []Expr
		for _, el := range e.Elems {
			out = append(out, el.Low, el.High)
		}
		return out
	}
	return nil
}
