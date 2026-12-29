package check

import (
	"fmt"
	"go/format"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/leonhardholz/gopas/internal/ast"
	"github.com/leonhardholz/gopas/runtime"
)

// Options selects the checks the generated program performs.
// The defaults match Turbo Pascal: short-circuit boolean operators,
// wrap on overflow, and no range checks. Division by zero always panics.
// Range checks cover subrange stores, set members, for-statement bounds,
// chr, succ, pred, case labels, and pack and unpack.
// An index outside a Go array still panics, because a Go array cannot
// turn that check off without leaving the array's bounds.
type Options struct {
	CompleteBool bool
	Overflow     bool
	Range        bool
	// DisposeExpr has no effect any more. dispose always allows a pointer
	// expression: ISO 7185, 6.6.5.3.
	DisposeExpr bool
}

// Generate translates p into a Go program in package main.
// The runtime is copied into that file. When p violates the language
// rules, Generate returns those errors and no source.
func Generate(p *ast.Program, opt *Options) (string, []Error) {
	if p == nil {
		return "", []Error{{Msg: "no program"}}
	}
	c := newChecker()
	if opt != nil {
		c.opt = *opt
	}
	c.run(p)
	if len(c.errs) > 0 {
		return "", c.errs
	}
	g := &gen{b: &strings.Builder{}, c: c, strs: map[int]bool{}, withTmp: map[ast.Expr]string{}}
	if opt != nil {
		g.opt = *opt
	}
	g.program(p)
	if len(g.problems) > 0 {
		return g.file(), g.problems
	}
	src, err := dropParens(g.file())
	if err != nil {
		return src, []Error{{Msg: "go/parser: " + err.Error()}}
	}
	if g.part != 0 {
		src, err = runtime.Bundle(src, g.part)
		if err != nil {
			return src, []Error{{Msg: err.Error()}}
		}
	}
	pretty, err := format.Source([]byte(src))
	if err != nil {
		return src, []Error{{Msg: "go/format: " + err.Error()}}
	}
	return string(pretty), nil
}

type gen struct {
	c       *checker
	opt     Options
	b       *strings.Builder
	ind     int
	n       int
	tn      int
	part    runtime.Part
	needMax bool
	strs    map[int]bool
	names   map[Type]string
	// typeNames has the Pascal name of every type, in any routine.
	typeNames map[string]bool
	queue     []Type
	aliases   []string
	withTmp   map[ast.Expr]string
	withLive  []ast.Expr
	emitted   map[*obj]bool
	taken     map[string]bool
	enumName  map[enumKey]string
	fn        *obj
	depth     int
	frames    []*labFrame
	labels    []string        // labels that the current block declares
	jumps     map[string]bool // labels that the current block jumps to
	ready     []*labFrame
	frameAt   int
	resName   map[*obj]string
	problems  []Error
	// copyOf reports whether a conformant value parameter is copied.
	// Missing entries are copied too.
	copyOf map[*parm]bool
	// bodies is the declaration of a routine that has its body.
	bodies map[*obj]ast.Routine
	// closure is a routine that must be a function variable, because it
	// uses an enclosing activation. Every other routine is a Go function.
	closure map[*obj]bool
	fnGo    map[*obj]string
	prog    *scope
	// shared is the program variables that a routine uses. The others can
	// be locals of main.
	shared map[*obj]bool
	level  map[string]string
	top    bool
	// uses is the parameters and locals of the routines being generated.
	// A read of one is recorded on the object, so a nested parameter is
	// not a use of an outer variable with the same spelling.
	uses []*useFrame
	used map[*obj]bool
}

// useFrame is one routine's parameters and locals that Go would reject
// if they were never read. The Go name is the one to discard.
type useFrame struct {
	objs []*obj
	name map[*obj]string
}

// labFrame is one statement list that contains a label or a goto.
// pc is declared in the enclosing function before any nested routine,
// so a goto in a nested routine can store the target label there.
type labFrame struct {
	pc     string
	loop   string
	first  int
	depth  int
	labels map[int]bool
	far    bool // a nested routine jumps to one of the labels
}

func (g *gen) errf(format string, args ...any) {
	g.problems = append(g.problems, Error{Msg: fmt.Sprintf(format, args...)})
}

func (g *gen) line(format string, args ...any) {
	for i := 0; i < g.ind; i++ {
		g.b.WriteByte('\t')
	}
	if len(args) == 0 {
		g.b.WriteString(format)
	} else {
		fmt.Fprintf(g.b, format, args...)
	}
	g.b.WriteByte('\n')
}

func (g *gen) use(p runtime.Part) { g.part |= p }

func (g *gen) useFile(t Type) {
	if _, ok := t.(*fileType); ok {
		g.use(runtime.PartFile)
		return
	}
	g.use(runtime.PartText)
}

func (g *gen) fresh() string {
	s := fmt.Sprintf("_t%d", g.n)
	g.n++
	return s
}

func (g *gen) file() string {
	types := g.declTypes()
	var b strings.Builder
	b.WriteString("package main\n\n")
	if g.needMax {
		b.WriteString("const maxint = int(^uint(0) >> 1)\n\n")
	}
	if len(g.strs) > 0 {
		ns := make([]int, 0, len(g.strs))
		for n := range g.strs {
			ns = append(ns, n)
		}
		sort.Ints(ns)
		b.WriteString("type (\n")
		for _, n := range ns {
			fmt.Fprintf(&b, "\tstr%d [%d]uint8\n", n, n)
		}
		b.WriteString(")\n\n")
	}
	b.WriteString(types)
	b.WriteString(g.b.String())
	return b.String()
}

func (g *gen) program(p *ast.Program) {
	g.names = map[Type]string{}
	g.emitted = map[*obj]bool{}
	g.typeNames = map[string]bool{}
	g.noteTypeNames(p.Types, p.Routines)
	g.classify(p)
	g.reserveRuntime()
	if g.c.usedInput {
		g.use(runtime.PartText)
		g.line("var %s rtText", g.hoist("input"))
		g.line("var rtProgramInput *rtText")
	}
	if g.c.usedOutput {
		g.use(runtime.PartText)
		g.line("var %s rtText", g.hoist("output"))
		g.line("var rtProgramOutput *rtText")
	}
	g.top = true
	g.emitConsts(p.Consts)
	g.bindTypes(p.Types)
	for _, d := range p.Vars {
		g.goType(g.typ(d.Type))
	}
	locals := g.emitGlobals(p.Vars)
	g.top = false
	g.nameLifted(p.Routines)
	g.emitLifted(p.Routines)
	g.line("func main() {")
	g.ind++
	g.use(runtime.PartStop)
	g.line("defer rtStop()")
	top := g.b.Len()
	if g.c.usedInput {
		g.line("%s = rtInput()", g.hoist("input"))
		g.line("rtProgramInput = &%s", g.hoist("input"))
	}
	if g.c.usedOutput {
		g.line("%s = rtOutput()", g.hoist("output"))
		g.line("rtProgramOutput = &%s", g.hoist("output"))
		g.line("defer %s.Flush()", g.hoist("output"))
		if g.c.usedInput {
			g.line("rtProgramInput.FlushFirst(rtProgramOutput)")
		}
	}
	g.pushUses()
	for _, o := range locals {
		name := g.hoist(o.name)
		g.line("var %s %s", name, g.goType(o.typ))
		g.track(o, name)
	}
	g.bindFiles(p.Files)
	g.finish(blk{labels: p.Labels, routines: p.Routines, body: p.Body})
	g.ind--
	g.line("}")
	if g.part&(runtime.PartText|runtime.PartFile) != 0 {
		// Only now it is known that there are files. rtStop ends the program,
		// so it has to run after the files are closed.
		text := g.b.String()
		g.b.Reset()
		g.b.WriteString(text[:top] + "\tdefer rtCleanup()\n" + text[top:])
	}
}

type blk struct {
	labels   []string
	consts   []*ast.ConstDef
	types    []*ast.TypeDef
	vars     []*ast.Decl
	routines []ast.Routine
	body     []ast.Stmt
	result   Type
	files    []string
}

func (g *gen) block(b blk) {
	g.emitConsts(b.consts)
	g.bindTypes(b.types)
	for _, d := range b.vars {
		g.goType(g.typ(d.Type))
	}
	g.emitVars(b.vars)
	g.bindFiles(b.files)
	g.finish(b)
}

func (g *gen) finish(b blk) {
	frames := g.collectFrames(b.body)
	if len(frames) > 0 && labeled(b.body) {
		// Only labels of the block's own statement list can be reached
		// from a nested routine, and that list has the first frame.
		f := frames[0]
		f.far = jumpsInto(b.routines, b.labels)
		if f.far {
			g.line("var %s int = %d", f.pc, f.first)
		}
	}
	g.frames = append(g.frames, frames...)
	savedLabels, savedJumps := g.labels, g.jumps
	g.labels, g.jumps = b.labels, map[string]bool{}
	eachGoto(b.body, func(l string) { g.jumps[l] = true })
	savedReady, savedAt := g.ready, g.frameAt
	g.ready, g.frameAt = frames, 0
	g.emitRoutines(b.routines)
	g.statements(b.body)
	g.discardUses()
	g.frames = g.frames[:len(g.frames)-len(frames)]
	g.ready, g.frameAt = savedReady, savedAt
	g.labels, g.jumps = savedLabels, savedJumps
	if b.result != nil {
		g.line("return %s", g.resultVar(g.fn))
	}
}

// jumpsInto reports that a routine, or one nested in it, has a goto to one of
// labels. A routine that declares the same label hides it.
func jumpsInto(routines []ast.Routine, labels []string) bool {
	for _, r := range routines {
		var own []string
		var nested []ast.Routine
		var body []ast.Stmt
		switch r := r.(type) {
		case *ast.Proc:
			own, nested, body = r.Labels, r.Routines, r.Body
		case *ast.Func:
			own, nested, body = r.Labels, r.Routines, r.Body
		}
		var visible []string
		for _, l := range labels {
			if !hasLabel(own, l) {
				visible = append(visible, l)
			}
		}
		if len(visible) == 0 {
			continue
		}
		found := false
		eachGoto(body, func(l string) { found = found || hasLabel(visible, l) })
		if found || jumpsInto(nested, visible) {
			return true
		}
	}
	return false
}

func hasLabel(labels []string, l string) bool {
	for _, x := range labels {
		if x == l {
			return true
		}
	}
	return false
}

// eachGoto calls f with the label of every goto in body.
func eachGoto(body []ast.Stmt, f func(label string)) {
	for _, s := range body {
		switch s := s.(type) {
		case *ast.Goto:
			f(s.Label)
		case *ast.Labeled:
			eachGoto([]ast.Stmt{s.Stmt}, f)
		case *ast.Compound:
			eachGoto(s.Body, f)
		case *ast.If:
			eachGoto([]ast.Stmt{s.Then, s.Else}, f)
		case *ast.While:
			eachGoto([]ast.Stmt{s.Body}, f)
		case *ast.Repeat:
			eachGoto(s.Body, f)
		case *ast.For:
			eachGoto([]ast.Stmt{s.Body}, f)
		case *ast.Case:
			for _, arm := range s.Arms {
				eachGoto([]ast.Stmt{arm.Stmt}, f)
			}
		case *ast.With:
			eachGoto([]ast.Stmt{s.Body}, f)
		}
	}
}

// pushUses starts a routine's list of names Go requires to be read.
func (g *gen) pushUses() {
	g.uses = append(g.uses, &useFrame{name: map[*obj]string{}})
}

// track remembers a parameter or local. name is its Go spelling.
func (g *gen) track(o *obj, name string) {
	if o == nil || name == "" || name == "_" || len(g.uses) == 0 {
		return
	}
	f := g.uses[len(g.uses)-1]
	if _, ok := f.name[o]; ok {
		return
	}
	f.name[o] = name
	f.objs = append(f.objs, o)
}

// trackLocal tracks a declaration of the routine being written.
func (g *gen) trackLocal(name, goName string) {
	if !g.top && g.fn != nil && g.fn.inner != nil {
		g.track(g.fn.inner.objs[name], goName)
	}
}

// noteUse records a use of o. A plain assignment of the whole variable does not.
func (g *gen) noteUse(o *obj) {
	if o == nil {
		return
	}
	if g.used == nil {
		g.used = map[*obj]bool{}
	}
	g.used[o] = true
}

// discardUses emits _ = name for every tracked name that was never read.
// The reference does not take the address, so the value can stay in a
// register and the routine can be inlined.
func (g *gen) discardUses() {
	if len(g.uses) == 0 {
		return
	}
	f := g.uses[len(g.uses)-1]
	g.uses = g.uses[:len(g.uses)-1]
	for _, o := range f.objs {
		if g.used[o] {
			continue
		}
		g.line("_ = %s", f.name[o])
	}
}

func (g *gen) emitConsts(defs []*ast.ConstDef) {
	for _, d := range defs {
		name := g.declName(d.Name)
		v := g.value(d.Value)
		// A string constant is an array, which Go cannot put in a const.
		if _, ok := stringLen(g.op(d.Value).typ); ok {
			g.line("var %s = %s", name, v)
			g.trackLocal(d.Name, name)
			continue
		}
		g.line("const %s = %s", name, v)
	}
}

// emitGlobals declares the program variables and returns those that main
// declares itself. Go keeps a local in a register, but not a global. An array
// or a record gains little, and a large one would only grow the stack.
func (g *gen) emitGlobals(defs []*ast.Decl) (locals []*obj) {
	for _, d := range defs {
		t := g.goType(g.typ(d.Type))
		for _, name := range d.Names {
			var o *obj
			if g.prog != nil {
				o = g.prog.objs[name]
			}
			if o != nil && !g.shared[o] && simpleOrPointer(o.typ) {
				locals = append(locals, o)
				continue
			}
			g.line("var %s %s", g.hoist(name), t)
		}
	}
	return locals
}

func (g *gen) emitVars(defs []*ast.Decl) {
	for _, d := range defs {
		t := g.goType(g.typ(d.Type))
		for _, name := range d.Names {
			n := g.declName(name)
			g.line("var %s %s", n, t)
			g.trackLocal(name, n)
			g.closeFiles(n, g.typ(d.Type))
		}
	}
}

// closeFiles closes the files in the local variable v when its routine ends.
func (g *gen) closeFiles(v string, t Type) {
	if isFile(t) {
		g.line("defer %s.Close()", v)
		return
	}
	if !containsFile(t) {
		return
	}
	var walk func(v string, t Type)
	walk = func(v string, t Type) {
		switch t := t.(type) {
		case *arrayType:
			i := g.fresh()
			g.line("for %s := range %s {", i, v)
			g.ind++
			walk(v+"["+i+"]", t.elem)
			g.ind--
			g.line("}")
		case *recordType:
			for _, f := range t.fields {
				if containsFile(f.typ) {
					walk(v+"."+g.goName(f.name), f.typ)
				}
			}
		default:
			g.line("%s.Close()", v)
		}
	}
	g.line("defer func() {")
	g.ind++
	walk(v, t)
	g.ind--
	g.line("}()")
}

func (g *gen) declName(name string) string {
	if g.top {
		return g.hoist(name)
	}
	return g.valName(name)
}

// hoist is the Go name of a program-level declaration. The name is chosen
// once, and it avoids package-level names that belong to the runtime.
func (g *gen) hoist(name string) string {
	if g.level == nil {
		g.level = map[string]string{}
	}
	if n, ok := g.level[name]; ok {
		return n
	}
	n := g.unique(g.valName(name))
	g.level[name] = n
	return n
}

// reserveRuntime keeps global names away from func main and the imports.
func (g *gen) reserveRuntime() {
	// Other runtime names have an upper-case letter, which no name from a
	// Pascal program has.
	g.reserve("main")
	g.reserve("init")
	for _, n := range runtime.Imports() {
		g.reserve(n)
	}
}

func (g *gen) bindFiles(files []string) {
	for _, name := range files {
		if name == "input" || name == "output" {
			continue
		}
		g.use(runtime.PartText)
		id := g.valName(name)
		if n, ok := g.level[name]; ok {
			id = n
		}
		g.line("%s.Bind(%s)", id, strconv.Quote(name))
	}
}

// emitRoutines writes the routines that close over this activation.
// Routines that do not are package-level functions, emitted by emitLifted.
func (g *gen) emitRoutines(rs []ast.Routine) {
	var closed []ast.Routine
	for _, r := range rs {
		if g.closed(g.c.sigOf[r]) {
			closed = append(closed, r)
		}
	}
	for _, r := range closed {
		g.funcVar(r)
	}
	for _, r := range closed {
		g.funcBody(r)
	}
}

func (g *gen) funcVar(r ast.Routine) {
	o := g.c.sigOf[r]
	if o == nil || g.emitted[o] {
		return
	}
	g.emitted[o] = true
	g.noteConfCopy(r)
	parts := g.sigParts(o.params)
	res := ""
	if o.kind == kindFunc {
		res = " " + g.goType(o.typ)
	}
	g.line("var %s func(%s)%s", g.fnName(o), strings.Join(parts, ", "), res)
}

func (g *gen) funcBody(r ast.Routine) {
	if !g.c.bodyOf[r] {
		return
	}
	o := g.c.sigOf[r]
	if o == nil {
		return
	}
	g.noteConfCopy(r)
	parts := g.sigParts(o.params)
	res := ""
	var result Type
	b := blk{}
	switch r := r.(type) {
	case *ast.Proc:
		b = blk{labels: r.Labels, consts: r.Consts, types: r.Types, vars: r.Vars, routines: r.Routines, body: r.Body}
	case *ast.Func:
		result = o.typ
		res = " " + g.goType(result)
		b = blk{labels: r.Labels, consts: r.Consts, types: r.Types, vars: r.Vars, routines: r.Routines, body: r.Body, result: result}
	}
	prevFn, prevDepth := g.fn, g.depth
	g.fn = o
	g.depth++
	if g.closed(o) {
		g.line("%s = func(%s)%s {", g.fnName(o), strings.Join(parts, ", "), res)
	} else {
		g.line("func %s(%s)%s {", g.fnName(o), strings.Join(parts, ", "), res)
	}
	g.ind++
	if result != nil {
		g.line("var %s %s", g.resultVar(o), g.goType(result))
	}
	g.pushUses()
	g.trackParams(o)
	g.prologue(o.params)
	g.block(b)
	g.ind--
	g.line("}")
	g.fn, g.depth = prevFn, prevDepth
	if g.closed(o) {
		// Assignment alone does not count as a use.
		g.line("_ = %s", g.fnName(o))
	}
}

func (g *gen) closed(o *obj) bool {
	return o != nil && g.closure[o]
}

func (g *gen) fnName(o *obj) string {
	if o == nil {
		return "missing"
	}
	if o.param {
		g.noteUse(o)
	}
	if n, ok := g.fnGo[o]; ok {
		return n
	}
	return g.valName(o.name)
}

// trackParams records the routine's parameters and bound identifiers.
func (g *gen) trackParams(o *obj) {
	if o == nil {
		return
	}
	for _, p := range o.params {
		name := g.valName(p.name)
		if g.copies(p) {
			name = "_" + name
		}
		var ob *obj
		if o.inner != nil {
			ob = o.inner.objs[p.name]
		}
		g.track(ob, name)
		for _, b := range p.bounds {
			g.track(b, g.valName(b.name))
		}
	}
}

func (g *gen) reserve(name string) {
	if g.taken == nil {
		g.taken = map[string]bool{}
	}
	g.taken[g.goName(name)] = true
}

func (g *gen) nameLifted(rs []ast.Routine) {
	g.nameLiftedList(rs)
}

func (g *gen) nameLiftedList(rs []ast.Routine) {
	for _, r := range rs {
		o := g.c.sigOf[r]
		if o != nil && g.c.bodyOf[r] && !g.closed(o) {
			if g.fnGo == nil {
				g.fnGo = map[*obj]string{}
			}
			if _, ok := g.fnGo[o]; !ok {
				g.fnGo[o] = g.unique(g.valName(o.name))
			}
		}
		g.nameLiftedList(nestedRoutines(r))
	}
}

func (g *gen) emitLifted(rs []ast.Routine) {
	for _, r := range rs {
		o := g.c.sigOf[r]
		if o != nil && g.c.bodyOf[r] && !g.closed(o) {
			g.funcBody(r)
		}
		g.emitLifted(nestedRoutines(r))
	}
}

type routInfo struct {
	obj    *obj
	parent *routInfo
	labels []string
	refs   []*obj
}

func nestedRoutines(r ast.Routine) []ast.Routine {
	switch r := r.(type) {
	case *ast.Proc:
		return r.Routines
	case *ast.Func:
		return r.Routines
	default:
		return nil
	}
}

func routineLabels(r ast.Routine) []string {
	switch r := r.(type) {
	case *ast.Proc:
		return r.Labels
	case *ast.Func:
		return r.Labels
	default:
		return nil
	}
}

// classify marks routines that use an enclosing activation.
// A routine that only uses program variables can be a Go function,
// which the compiler can inline. A nested routine that reads its
// parent's variables stays a function variable.
func (g *gen) classify(p *ast.Program) {
	g.closure = map[*obj]bool{}
	g.shared = map[*obj]bool{}
	g.bodies = map[*obj]ast.Routine{}
	for _, r := range p.Routines {
		if o := g.c.sigOf[r]; o != nil && o.block != nil {
			g.prog = o.block
			break
		}
	}
	if g.prog == nil {
		for _, op := range g.c.raw {
			o := op.obj
			if o != nil && o.block != nil && o.block.parent != nil && o.block.parent.parent == nil {
				g.prog = o.block
				break
			}
		}
	}
	var infos []*routInfo
	var walk func(ast.Routine, *routInfo)
	walk = func(r ast.Routine, parent *routInfo) {
		o := g.c.sigOf[r]
		if o == nil || !g.c.bodyOf[r] {
			return
		}
		g.bodies[o] = r
		info := &routInfo{obj: o, parent: parent, labels: routineLabels(r)}
		g.scanRoutine(o, r, info)
		infos = append(infos, info)
		for _, n := range nestedRoutines(r) {
			walk(n, info)
		}
	}
	for _, r := range p.Routines {
		walk(r, nil)
	}
	for {
		changed := false
		for _, info := range infos {
			for _, callee := range info.refs {
				if callee == info.obj || !g.closure[callee] || ownedBy(info.obj, callee) {
					continue
				}
				if g.closeUntilContainer(info, callee) {
					changed = true
				}
			}
		}
		if !changed {
			return
		}
	}
}

func (g *gen) scanRoutine(o *obj, r ast.Routine, info *routInfo) {
	var consts []*ast.ConstDef
	var types []*ast.TypeDef
	var vars []*ast.Decl
	var body []ast.Stmt
	switch r := r.(type) {
	case *ast.Proc:
		consts, types, vars, body = r.Consts, r.Types, r.Vars, r.Body
	case *ast.Func:
		consts, types, vars, body = r.Consts, r.Types, r.Vars, r.Body
	default:
		return
	}
	for _, d := range consts {
		g.scanExpr(o, d.Value, info)
	}
	for _, d := range types {
		g.scanType(o, d.Type, info)
	}
	for _, d := range vars {
		g.scanType(o, d.Type, info)
	}
	g.scanStmts(o, body, routineLabels(r), info)
}

func (g *gen) scanStmts(o *obj, body []ast.Stmt, labels []string, info *routInfo) {
	for _, s := range body {
		g.scanStmt(o, s, labels, info)
	}
}

func (g *gen) scanStmt(o *obj, s ast.Stmt, labels []string, info *routInfo) {
	if s == nil {
		return
	}
	switch s := s.(type) {
	case *ast.Assign:
		g.scanExpr(o, s.Left, info)
		g.scanExpr(o, s.Value, info)
	case *ast.Read:
		g.noteRoutine(g.c.callOf[s], info)
		for _, v := range s.Vars {
			g.scanExpr(o, v, info)
		}
	case *ast.Call:
		g.noteRoutine(g.c.callOf[s], info)
		for _, a := range s.Args {
			g.scanExpr(o, a, info)
		}
	case *ast.Write:
		g.noteRoutine(g.c.callOf[s], info)
		for _, a := range s.Args {
			g.scanExpr(o, a.Value, info)
			g.scanExpr(o, a.Width, info)
			g.scanExpr(o, a.Frac, info)
		}
	case *ast.Compound:
		g.scanStmts(o, s.Body, labels, info)
	case *ast.If:
		g.scanExpr(o, s.Cond, info)
		g.scanStmt(o, s.Then, labels, info)
		g.scanStmt(o, s.Else, labels, info)
	case *ast.While:
		g.scanExpr(o, s.Cond, info)
		g.scanStmt(o, s.Body, labels, info)
	case *ast.Repeat:
		g.scanStmts(o, s.Body, labels, info)
		g.scanExpr(o, s.Cond, info)
	case *ast.For:
		g.scanExpr(o, s.From, info)
		g.scanExpr(o, s.To, info)
		g.scanStmt(o, s.Body, labels, info)
	case *ast.Case:
		g.scanExpr(o, s.Expr, info)
		for _, arm := range s.Arms {
			for _, lab := range arm.Labels {
				g.scanExpr(o, lab, info)
			}
			g.scanStmt(o, arm.Stmt, labels, info)
		}
	case *ast.With:
		for _, rec := range s.Recs {
			g.scanExpr(o, rec, info)
		}
		g.scanStmt(o, s.Body, labels, info)
	case *ast.Labeled:
		g.scanStmt(o, s.Stmt, labels, info)
	case *ast.Goto:
		if !hasLabel(labels, s.Label) {
			g.closeForGoto(info, s.Label)
		}
	}
}

// closeForGoto keeps every routine out to the label's block as a closure,
// so the generated function can store the target frame. The block that
// declares the label stays a normal function.
func (g *gen) closeForGoto(info *routInfo, label string) {
	for cur := info; cur != nil; cur = cur.parent {
		g.closure[cur.obj] = true
		if cur.parent != nil && hasLabel(cur.parent.labels, label) {
			return
		}
	}
}

func (g *gen) scanExpr(o *obj, e ast.Expr, info *routInfo) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *ast.Name:
		g.noteName(o, e, info)
	case *ast.CallExpr:
		g.noteRoutine(g.c.callOf[e], info)
		for _, a := range e.Args {
			g.scanExpr(o, a, info)
		}
	case *ast.Paren:
		g.scanExpr(o, e.X, info)
	case *ast.Unary:
		g.scanExpr(o, e.X, info)
	case *ast.Binary:
		g.scanExpr(o, e.Left, info)
		g.scanExpr(o, e.Right, info)
	case *ast.Indexed:
		g.scanExpr(o, e.Base, info)
		for _, ix := range e.Indexes {
			g.scanExpr(o, ix, info)
		}
	case *ast.Select:
		g.scanExpr(o, e.Base, info)
	case *ast.Deref:
		g.scanExpr(o, e.Base, info)
	case *ast.SetLit:
		for _, el := range e.Elems {
			g.scanExpr(o, el.Low, info)
			g.scanExpr(o, el.High, info)
		}
	}
}

func (g *gen) scanType(o *obj, t ast.Type, info *routInfo) {
	switch t := t.(type) {
	case *ast.Subrange:
		g.scanExpr(o, t.Low, info)
		g.scanExpr(o, t.High, info)
	case *ast.Array:
		for _, ix := range t.Index {
			g.scanType(o, ix, info)
		}
		g.scanType(o, t.Elem, info)
	case *ast.Set:
		g.scanType(o, t.Base, info)
	case *ast.File:
		g.scanType(o, t.Elem, info)
	case *ast.Record:
		g.scanFields(o, t.Fields, info)
	}
}

func (g *gen) scanFields(o *obj, f *ast.FieldList, info *routInfo) {
	if f == nil {
		return
	}
	for _, field := range f.Fixed {
		g.scanType(o, field.Type, info)
	}
	if f.Variant == nil {
		return
	}
	for _, arm := range f.Variant.Arms {
		for _, lab := range arm.Labels {
			g.scanExpr(o, lab, info)
		}
		g.scanFields(o, arm.Fields, info)
	}
}

func (g *gen) noteName(routine *obj, e *ast.Name, info *routInfo) {
	op := g.op(e)
	o := op.obj
	if o == nil {
		return
	}
	if op.fn && o != routine {
		g.closeUntil(info, o)
		return
	}
	switch o.kind {
	case kindVar:
		if o.block == g.prog {
			g.shared[o] = true
		}
		if g.captures(routine, o) {
			g.closeForCapture(info, o)
		}
	case kindConst:
		if enumConst(o) {
			return
		}
		if g.captures(routine, o) {
			g.closeForCapture(info, o)
		}
	case kindProc, kindFunc:
		g.noteRoutine(o, info)
	}
}

func enumConst(o *obj) bool {
	e, ok := host(o.typ).(*enumType)
	return ok && enumMember(e, o.name)
}

// closeUntil marks routine and each parent up to, but not including, owner.
// The captured variable then lives in the function that contains the closure.
func (g *gen) closeUntil(info *routInfo, owner *obj) {
	for cur := info; cur != nil && cur.obj != owner; cur = cur.parent {
		g.closure[cur.obj] = true
	}
}

// closeUntilContainer marks routine and each parent until the function that
// declares callee. A call of that closure can then see it.
func (g *gen) closeUntilContainer(info *routInfo, callee *obj) bool {
	changed := false
	for cur := info; cur != nil; cur = cur.parent {
		if !g.closure[cur.obj] {
			g.closure[cur.obj] = true
			changed = true
		}
		if callee.block == cur.obj.block {
			return changed
		}
	}
	return changed
}

// closeForCapture marks every routine out to the one that declares v.
func (g *gen) closeForCapture(info *routInfo, v *obj) {
	for cur := info; cur != nil; cur = cur.parent {
		g.closure[cur.obj] = true
		if cur.obj.block == v.block {
			return
		}
	}
}

func (g *gen) noteRoutine(o *obj, info *routInfo) {
	if o == nil || o.predef != "" {
		return
	}
	if o.param {
		// It is a variable of the routine that has the parameter.
		if g.captures(info.obj, o) {
			g.closeForCapture(info, o)
		}
		return
	}
	if o.kind != kindProc && o.kind != kindFunc {
		return
	}
	info.refs = append(info.refs, o)
}

// captures reports that v belongs to an activation outside routine,
// other than the program block. Program variables are package-level.
func (g *gen) captures(routine, v *obj) bool {
	if routine == nil || v == nil || routine.block == nil || v.block == nil || v.withBase != nil {
		return false
	}
	for s := routine.block; s != nil && s != g.prog; s = s.parent {
		if s == v.block {
			return true
		}
	}
	return false
}

func (g *gen) sigParts(ps []*parm) []string {
	var parts []string
	for i := 0; i < len(ps); {
		p := ps[i]
		if p.schema == nil {
			name := g.valName(p.name)
			switch p.kind {
			case parmProc:
				parts = append(parts, name+" "+g.funcType(p.params, nil))
			case parmFunc:
				parts = append(parts, name+" "+g.funcType(p.params, p.result))
			case parmVar:
				parts = append(parts, name+" *"+g.goType(p.typ))
			default:
				parts = append(parts, name+" "+g.goType(p.typ))
			}
			i++
			continue
		}
		sec := p.section
		var grp []*parm
		for i < len(ps) && ps[i].schema != nil && ps[i].section == sec {
			grp = append(grp, ps[i])
			i++
		}
		elem := g.goType(grp[0].schema.leaf())
		for _, q := range grp {
			name := g.valName(q.name)
			if g.copies(q) {
				name = "_" + name
			}
			parts = append(parts, name+" *"+elem)
		}
		for _, b := range grp[0].bounds {
			parts = append(parts, g.valName(b.name)+" "+g.goType(b.typ))
		}
	}
	return parts
}

func (g *gen) funcType(ps []*parm, result Type) string {
	parts := g.sigParts(ps)
	if result == nil {
		return "func(" + strings.Join(parts, ", ") + ")"
	}
	return "func(" + strings.Join(parts, ", ") + ") " + g.goType(result)
}

func (g *gen) prologue(ps []*parm) {
	for _, p := range ps {
		if !g.copies(p) {
			continue
		}
		g.use(runtime.PartMem)
		elem := g.goType(p.schema.leaf())
		n := g.sizeExpr(p.bounds)
		buf := "_buf" + g.valName(p.name)
		nn := "_n" + g.valName(p.name)
		src := "_" + g.valName(p.name)
		dst := g.valName(p.name)
		if g.fn != nil && g.fn.inner != nil {
			g.noteUse(g.fn.inner.objs[p.name])
		}
		g.line("%s := %s", nn, n)
		g.line("%s := make([]%s, %s)", buf, elem, nn)
		g.line("if %s > 0 { rtMove(%s, &%s[0], %s) }", nn, src, buf, nn)
		g.line("var %s *%s", dst, elem)
		g.line("if %s > 0 { %s = &%s[0] }", nn, dst, buf)
		g.line("_ = %s", dst)
		g.line("_ = %s", buf)
	}
}

// ownedBy reports that v is a local or value parameter of routine or of a
// routine nested inside it.
func ownedBy(routine *obj, v *obj) bool {
	if routine == nil || v == nil || v.block == nil || routine.block == nil {
		return false
	}
	for s := v.block; s != nil; s = s.parent {
		if s.parent == routine.block {
			return true
		}
	}
	return false
}

func (g *gen) sizeExpr(b []*obj) string {
	if len(b) < 2 {
		return "0"
	}
	var parts []string
	for i := 0; i+1 < len(b); i += 2 {
		lo := g.asIntGo(b[i].typ, g.boundGo(b[i]))
		hi := g.asIntGo(b[i+1].typ, g.boundGo(b[i+1]))
		parts = append(parts, fmt.Sprintf("((%s)-(%s)+1)", hi, lo))
	}
	return strings.Join(parts, "*")
}

func (g *gen) statements(body []ast.Stmt) {
	if !labeled(body) {
		for _, s := range body {
			g.stmt(s)
		}
		return
	}
	segs := segments(body)
	if len(segs) == 0 {
		return
	}
	if g.frameAt >= len(g.ready) {
		g.errf("missing goto frame")
		return
	}
	f := g.ready[g.frameAt]
	g.frameAt++
	if !f.far {
		for _, s := range body {
			g.listed(s)
		}
		return
	}
	// A nested routine jumps to a label here. The jump arrives as a panic, so
	// the list has to be entered again at the label, which goto cannot do.
	id, loop := f.pc, f.loop
	g.use(runtime.PartGoto)
	g.line("for !func() (_done bool) {")
	g.ind++
	g.line("defer rtLand(&%s)", id)
	g.line("%s:", loop)
	g.line("for {")
	g.ind++
	g.line("switch %s {", id)
	for i, seg := range segs {
		g.line("case %d:", seg.id)
		g.ind++
		for _, s := range seg.stmts {
			g.stmt(s)
		}
		if !endsGoto(seg.stmts) {
			if i+1 < len(segs) {
				g.line("%s = %d", id, segs[i+1].id)
				g.line("continue %s", loop)
			} else {
				g.line("break %s", loop)
			}
		}
		g.ind--
	}
	g.line("default:")
	g.ind++
	g.line("break %s", loop)
	g.ind--
	g.line("}")
	g.ind--
	g.line("}")
	g.line("return true")
	g.ind--
	g.line("}() {")
	g.line("}")
}

// listed is one statement of a list that has a label or a goto. Go does not
// allow a goto over a declaration in the same block, so a statement that
// declares a temporary gets its own block.
func (g *gen) listed(s ast.Stmt) {
	if lab, ok := s.(*ast.Labeled); ok {
		g.label(lab.Label)
		s = lab.Stmt
	}
	outer := g.b
	g.b = &strings.Builder{}
	g.stmt(s)
	text := g.b.String()
	g.b = outer
	if declares(text, g.ind) {
		g.line("{")
		g.b.WriteString(text)
		g.line("}")
		return
	}
	g.b.WriteString(text)
}

// label emits a label. Go rejects one that no goto uses.
func (g *gen) label(l string) {
	if g.jumps[l] {
		g.line("l%s:", l)
	}
}

// declares reports that text has a declaration at indentation ind.
func declares(text string, ind int) bool {
	tabs := strings.Repeat("\t", ind)
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, tabs) {
			continue
		}
		line = line[ind:]
		if strings.HasPrefix(line, "var ") {
			return true
		}
		// A temporary is an underscore name, and nothing else at the start
		// of a line is followed by :=.
		if i := strings.IndexByte(line, ' '); i > 0 && strings.HasPrefix(line[i:], " := ") {
			return true
		}
	}
	return false
}

type seg struct {
	id    int
	stmts []ast.Stmt
}

func (g *gen) collectFrames(body []ast.Stmt) []*labFrame {
	var out []*labFrame
	var walkBody func([]ast.Stmt)
	var walk func(ast.Stmt)
	walkBody = func(body []ast.Stmt) {
		if labeled(body) {
			segs := segments(body)
			if len(segs) > 0 {
				f := &labFrame{
					pc:     fmt.Sprintf("_pc%d", g.n),
					loop:   fmt.Sprintf("_L%d", g.n),
					first:  segs[0].id,
					depth:  g.depth,
					labels: map[int]bool{},
				}
				g.n++
				for _, seg := range segs {
					if seg.id >= 0 {
						f.labels[seg.id] = true
					}
				}
				out = append(out, f)
			}
		}
		for _, s := range body {
			walk(s)
		}
	}
	walk = func(s ast.Stmt) {
		if s == nil {
			return
		}
		switch s := s.(type) {
		case *ast.Labeled:
			walk(s.Stmt)
		case *ast.Compound:
			walkBody(s.Body)
		case *ast.If:
			walk(s.Then)
			walk(s.Else)
		case *ast.While:
			walk(s.Body)
		case *ast.Repeat:
			walkBody(s.Body)
		case *ast.For:
			walk(s.Body)
		case *ast.Case:
			for _, arm := range s.Arms {
				walk(arm.Stmt)
			}
		case *ast.With:
			walk(s.Body)
		}
	}
	walkBody(body)
	return out
}

func labeled(body []ast.Stmt) bool {
	for _, s := range body {
		switch s.(type) {
		case *ast.Labeled, *ast.Goto:
			return true
		}
	}
	return false
}

func endsGoto(stmts []ast.Stmt) bool {
	if len(stmts) == 0 {
		return false
	}
	_, ok := stmts[len(stmts)-1].(*ast.Goto)
	return ok
}

func segments(body []ast.Stmt) []seg {
	// The statements before the first label are not label 0. Pascal labels
	// start at 0, so the prefix uses an id no label can have.
	cur := seg{id: -1}
	var out []seg
	started := false
	for _, s := range body {
		if s == nil {
			continue
		}
		if lab, ok := s.(*ast.Labeled); ok {
			if started {
				out = append(out, cur)
			}
			n, _ := strconv.Atoi(lab.Label)
			cur = seg{id: n}
			started = true
			if lab.Stmt != nil {
				cur.stmts = append(cur.stmts, lab.Stmt)
			}
			continue
		}
		cur.stmts = append(cur.stmts, s)
		started = true
	}
	if started {
		out = append(out, cur)
	}
	return out
}

func (g *gen) stmt(s ast.Stmt) {
	if s == nil {
		return
	}
	switch s := s.(type) {
	case *ast.Labeled:
		g.labeledStmt(s)
	case *ast.Assign:
		g.assign(s.Left, s.Value)
	case *ast.Call:
		g.callStmt(s)
	case *ast.Read:
		g.read(s)
	case *ast.Write:
		g.write(s)
	case *ast.Goto:
		g.gotoStmt(s)
	case *ast.Compound:
		g.line("{")
		g.ind++
		g.statements(s.Body)
		g.ind--
		g.line("}")
	case *ast.If:
		g.line("if %s {", g.value(s.Cond))
		g.ind++
		g.stmt(s.Then)
		g.ind--
		if s.Else != nil {
			g.line("} else {")
			g.ind++
			g.stmt(s.Else)
			g.ind--
		}
		g.line("}")
	case *ast.While:
		g.line("for %s {", g.value(s.Cond))
		g.ind++
		g.stmt(s.Body)
		g.ind--
		g.line("}")
	case *ast.Repeat:
		g.line("for {")
		g.ind++
		g.statements(s.Body)
		g.line("if %s {", g.value(s.Cond))
		g.ind++
		g.line("break")
		g.ind--
		g.line("}")
		g.ind--
		g.line("}")
	case *ast.For:
		g.forStmt(s)
	case *ast.Case:
		g.caseStmt(s)
	case *ast.With:
		g.withStmt(s)
	default:
		g.errf("unknown statement")
	}
}

// labeledStmt is a label on one statement, such as the else branch
// 6: case ... of false: goto 6. A statement list owns its own labels.
func (g *gen) labeledStmt(s *ast.Labeled) {
	g.label(s.Label)
	// The frame is here only while the statement is generated, because a goto
	// from outside may not enter it.
	if n, err := strconv.Atoi(s.Label); err == nil {
		g.frames = append(g.frames, &labFrame{depth: g.depth, labels: map[int]bool{n: true}})
		defer func() { g.frames = g.frames[:len(g.frames)-1] }()
	}
	g.stmt(s.Stmt)
}

func (g *gen) gotoStmt(s *ast.Goto) {
	n, err := strconv.Atoi(s.Label)
	if err != nil {
		g.errf("goto %s is not in a labeled block", s.Label)
		return
	}
	own := hasLabel(g.labels, s.Label)
	for i := len(g.frames) - 1; i >= 0; i-- {
		f := g.frames[i]
		if !f.labels[n] || own != (f.depth == g.depth) {
			continue
		}
		if !own {
			g.use(runtime.PartGoto)
			g.line("rtJump(&%s, %d)", f.pc, n)
			return
		}
		if f.far {
			g.line("%s = %d", f.pc, n)
			g.line("continue %s", f.loop)
			return
		}
		g.line("goto l%s", s.Label)
		return
	}
	g.errf("goto %s is not in a labeled block", s.Label)
}

func (g *gen) resultVar(o *obj) string {
	if g.resName == nil {
		g.resName = map[*obj]string{}
	}
	if n, ok := g.resName[o]; ok {
		return n
	}
	n := fmt.Sprintf("_res%d", len(g.resName))
	g.resName[o] = n
	return n
}

func (g *gen) assign(left, right ast.Expr) {
	dst := g.op(left)
	if dst.fn {
		name := g.resultVar(dst.obj)
		rhs := g.checked(dst.typ, g.value(right))
		g.line("%s = %s", name, g.cast(g.op(right).typ, dst.typ, rhs))
		return
	}
	if g.assignArray(left, right) {
		return
	}
	rhs := g.checked(dst.typ, g.value(right))
	g.line("%s = %s", g.storeTarget(left), g.cast(g.op(right).typ, dst.typ, rhs))
}

// assignArray copies one array into another when either side is a conformant
// array. Those are pointers to their first element, so a Go assignment would
// retarget the pointer instead of copying the value.
func (g *gen) assignArray(left, right ast.Expr) bool {
	if _, ok := g.op(left).typ.(*arrayType); !ok {
		return false
	}
	lv, rv := g.viewOf(left), g.viewOf(right)
	if lv.conf == nil && rv.conf == nil {
		return false
	}
	g.use(runtime.PartMem)
	schema := lv.conf
	if schema == nil {
		schema = rv.conf
	}
	g.line("rtMove(%s, %s, %s)", g.elemPtr(rv, schema), g.elemPtr(lv, schema), g.viewCount(lv, schema))
	return true
}

func (g *gen) elemPtr(v arrView, schema *confSchema) string {
	if v.conf != nil {
		return v.place
	}
	return "&(" + v.place + strings.Repeat("[0]", schema.depth()) + ")"
}

func (g *gen) viewCount(v arrView, schema *confSchema) string {
	if v.conf != nil {
		return g.sizeExpr(v.bnds)
	}
	n := 1
	t := v.typ
	for i := schema.depth(); i > 0; i-- {
		a, ok := t.(*arrayType)
		if !ok {
			break
		}
		lo, hi, known := ordinalSpan(a.index)
		size, fit := 0, false
		if known {
			size, fit = fitLen(lo, hi)
		}
		if !fit {
			return "0"
		}
		n *= size
		t = a.elem
	}
	return strconv.Itoa(n)
}

// checked is rhs with a range test around it when one is required. A
// subrange store and a set whose base is known are tested. The test is part
// of the expression, so it runs when and as often as the expression does.
func (g *gen) checked(dst Type, rhs string) string {
	if !g.opt.Range {
		return rhs
	}
	if lo, hi, ok := subrangeSpan(dst); ok {
		g.use(runtime.PartBase)
		switch host(dst) {
		case booleanType:
			return fmt.Sprintf("(rtInRange(rtB2I(%s), %s, %s) != 0)", rhs, g.intLit(lo), g.intLit(hi))
		case charType:
			// Go would take a character literal for a rune.
			return fmt.Sprintf("rtInRange[uint8](%s, %s, %s)", rhs, g.intLit(lo), g.intLit(hi))
		default:
			return fmt.Sprintf("rtInRange(%s, %s, %s)", rhs, g.intLit(lo), g.intLit(hi))
		}
	}
	if st, ok := dst.(*setType); ok {
		if lo, hi, ok := ordinalSpan(st.base); ok {
			g.use(runtime.PartBase)
			return fmt.Sprintf("rtSetFit(rtBits(%s), %s, %s)", rhs, g.intLit(lo), g.intLit(hi))
		}
	}
	return rhs
}

func subrangeSpan(t Type) (int64, int64, bool) {
	s, ok := t.(*subrangeType)
	if !ok || s.lo == nil || s.hi == nil || !s.lo.known || !s.hi.known {
		return 0, 0, false
	}
	return s.lo.n, s.hi.n, true
}

func (g *gen) forStmt(s *ast.For) {
	o := g.c.forOf[s]
	t := integerType
	if o != nil && o.typ != nil {
		t = o.typ
	}
	name := g.valName(s.Name)
	if o != nil && o.block == g.prog && g.prog != nil {
		name = g.hoist(o.name)
	}
	g.noteUse(o)
	from := g.cast(g.op(s.From).typ, t, g.value(s.From))
	to := g.cast(g.op(s.To).typ, t, g.value(s.To))
	op := "<="
	if s.Down {
		op = ">="
	}
	if g.canPass(s, t) {
		g.line("for %s = %s; %s %s %s; %s {", name, from, name, op, to, step(name, t, s.Down))
		g.ind++
		g.stmt(s.Body)
		g.ind--
		g.line("}")
		return
	}
	// The variable must not go past the last value, which can be the largest
	// one there is.
	a, b := g.fresh(), g.fresh()
	g.line("{")
	g.ind++
	// Two statements, because Go could call a function in the last value before
	// it reads a variable in the first one.
	g.line("var %s %s = %s", a, g.goType(t), from)
	g.line("var %s %s = %s", b, g.goType(t), to)
	g.line("if %s {", g.rel(a, b, t, op))
	g.ind++
	if lo, hi, ok := subrangeSpan(t); ok && g.opt.Range {
		g.use(runtime.PartBase)
		g.line("rtInRange(%s, %s, %s)", g.asIntGo(t, a), g.intLit(lo), g.intLit(hi))
		g.line("rtInRange(%s, %s, %s)", g.asIntGo(t, b), g.intLit(lo), g.intLit(hi))
	}
	g.line("for %s = %s; ; %s {", name, a, step(name, t, s.Down))
	g.ind++
	g.stmt(s.Body)
	g.line("if %s == %s {", name, b)
	g.ind++
	g.line("break")
	for i := 0; i < 4; i++ {
		g.ind--
		g.line("}")
	}
}

// canPass reports that the variable of the loop, whose type is t, can hold the
// value after a constant last one, so a plain Go loop ends.
func (g *gen) canPass(s *ast.For, t Type) bool {
	last := g.op(s.To).val
	if !knownInt(last) {
		return false
	}
	if lo, hi, ok := subrangeSpan(t); ok && g.opt.Range {
		first := g.op(s.From).val
		if !knownInt(first) || first.n < lo || first.n > hi || last.n < lo || last.n > hi {
			return false
		}
	}
	switch host(t) {
	case booleanType:
		return false
	case charType:
		return s.Down && last.n > 0 || !s.Down && last.n < 255
	case integerType:
		// This holds for an int of 32 bits too.
		return last.n > -math.MaxInt32 && last.n < math.MaxInt32
	default:
		return true
	}
}

func (g *gen) rel(left, right string, t Type, op string) string {
	if host(t) != booleanType {
		return fmt.Sprintf("%s %s %s", left, op, right)
	}
	switch op {
	case "<=":
		return fmt.Sprintf("(!%s || %s)", left, right)
	case ">=":
		return fmt.Sprintf("(%s || !%s)", left, right)
	default:
		return fmt.Sprintf("%s %s %s", left, op, right)
	}
}

// step is the Go statement that takes a loop variable to the next value.
func step(name string, t Type, down bool) string {
	switch {
	case host(t) == booleanType:
		return name + " = !" + name
	case down:
		return name + "--"
	default:
		return name + "++"
	}
}

func (g *gen) caseStmt(s *ast.Case) {
	v := g.value(s.Expr)
	if op := g.op(s.Expr); host(op.typ) == charType && op.val != nil {
		// A character constant is a rune in Go, the labels need not be.
		v = "uint8(" + v + ")"
	}
	g.line("switch %s {", v)
	for _, arm := range s.Arms {
		labs := make([]string, len(arm.Labels))
		for i, lab := range arm.Labels {
			labs[i] = g.value(lab)
		}
		g.line("case %s:", strings.Join(labs, ", "))
		g.ind++
		g.stmt(arm.Stmt)
		g.ind--
	}
	if g.opt.Range {
		g.line("default:")
		g.ind++
		g.line("panic(\"case\")")
		g.ind--
	}
	g.line("}")
}

func (g *gen) withStmt(s *ast.With) {
	for _, rec := range s.Recs {
		tmp := g.fresh()
		g.line("%s := &(%s)", tmp, g.lvalue(rec))
		g.withTmp[rec] = tmp
	}
	g.withLive = append(g.withLive, s.Recs...)
	g.stmt(s.Body)
	g.withLive = g.withLive[:len(g.withLive)-len(s.Recs)]
	for _, rec := range s.Recs {
		g.line("_ = %s", g.withTmp[rec])
	}
}

// withRefs is the variables of the active with statements that p could point
// to. It is an error to dispose of one: ISO 7185, 6.5.4.
func (g *gen) withRefs(p Type) []string {
	ptr, ok := p.(*pointerType)
	if !ok {
		return nil
	}
	var out []string
	for _, rec := range g.withLive {
		if _, ok := unparen(rec).(*ast.Deref); ok && sameType(ptr.base, g.op(rec).typ) {
			out = append(out, g.withTmp[rec])
		}
	}
	return out
}

func (g *gen) callStmt(s *ast.Call) {
	o := g.c.callOf[s]
	if o != nil && o.predef != "" {
		g.predefStmt(o.predef, s.Args)
		return
	}
	g.line("%s", g.call(o, s.Args))
}

func (g *gen) call(o *obj, args []ast.Expr) string {
	if o != nil && o.predef != "" {
		return g.predefFun(o.predef, args)
	}
	name := "missing"
	var ps []*parm
	if o != nil {
		name = g.fnName(o)
		ps = o.params
	}
	return name + "(" + strings.Join(g.callArgs(ps, args), ", ") + ")"
}

func (g *gen) callArgs(ps []*parm, args []ast.Expr) []string {
	var out []string
	ai := 0
	for i := 0; i < len(ps) && ai < len(args); {
		p := ps[i]
		if p.schema == nil {
			switch p.kind {
			case parmProc, parmFunc:
				if n, ok := args[ai].(*ast.Name); ok {
					out = append(out, g.procArg(n))
				} else {
					g.errf("procedural argument is not a name")
				}
			case parmVar:
				out = append(out, g.addr(args[ai]))
			default:
				v := g.checked(p.typ, g.value(args[ai]))
				out = append(out, g.cast(g.op(args[ai]).typ, p.typ, v))
			}
			ai++
			i++
			continue
		}
		sec := p.section
		var grp []*parm
		for i < len(ps) && ps[i].schema != nil && ps[i].section == sec {
			grp = append(grp, ps[i])
			i++
		}
		var bounds []string
		for gi, q := range grp {
			if ai >= len(args) {
				break
			}
			ptr, dyn, nums := g.elemsOf(args[ai], q.schema)
			out = append(out, ptr)
			if gi == 0 {
				if dyn != nil {
					for bi, b := range q.bounds {
						if bi < len(dyn) {
							bounds = append(bounds, g.fromInt(b.typ, dyn[bi]))
						}
					}
				} else {
					for bi, b := range q.bounds {
						if bi < len(nums) {
							bounds = append(bounds, g.boundLit(nums[bi], b.typ))
						}
					}
				}
			}
			ai++
		}
		out = append(out, bounds...)
	}
	return out
}

func (g *gen) addr(e ast.Expr) string {
	if n, ok := e.(*ast.Name); ok {
		op := g.op(e)
		if op.obj != nil && op.obj.byRef && op.obj.withBase == nil && op.obj.schema == nil {
			g.noteUse(op.obj)
			return g.valName(n.Ident)
		}
	}
	return "&(" + g.lvalue(e) + ")"
}

func (g *gen) predefStmt(name string, args []ast.Expr) {
	switch name {
	case "rewrite", "reset", "get", "put":
		if len(args) != 1 {
			return
		}
		g.useFile(g.op(args[0]).typ)
		meth := strings.ToUpper(name[:1]) + name[1:]
		g.line("%s.%s()", g.lvalue(args[0]), meth)
	case "readln":
		g.use(runtime.PartText)
		g.line("rtProgramInput.ReadLn()")
	case "writeln":
		g.use(runtime.PartText)
		g.line("rtProgramOutput.Ln()")
	case "page":
		g.use(runtime.PartText)
		recv := "rtProgramOutput"
		if len(args) == 1 {
			recv = g.lvalue(args[0])
		}
		g.line("%s.Page()", recv)
	case "new":
		if len(args) < 1 {
			return
		}
		op := g.op(args[0])
		p, ok := op.typ.(*pointerType)
		if !ok || p.base == nil {
			g.errf("new requires a pointer")
			return
		}
		g.line("%s = new(%s)", g.storeTarget(args[0]), g.goType(p.base))
	case "dispose":
		if len(args) < 1 {
			return
		}
		op := g.op(args[0])
		refs := g.withRefs(op.typ)
		if len(refs) == 0 {
			if op.vr {
				g.line("%s = nil", g.storeTarget(args[0]))
			} else {
				// The pointer is a temporary. Nothing remains to clear.
				g.line("_ = %s", g.value(args[0]))
			}
			return
		}
		// The argument is evaluated once.
		p, v := g.fresh(), g.value(args[0])
		if op.vr {
			g.line("%s := &(%s)", p, g.lvalue(args[0]))
			v = "*" + p
		} else {
			g.line("%s := %s", p, v)
			v = p
		}
		for i, ref := range refs {
			refs[i] = v + " == " + ref
		}
		g.line("if %s {", strings.Join(refs, " || "))
		g.ind++
		g.line("panic(\"dispose of a variable in use by with\")")
		g.ind--
		g.line("}")
		if op.vr {
			g.line("%s = nil", v)
		}
	case "pack":
		if len(args) != 3 {
			return
		}
		g.transfer(args[0], args[1], args[2], true)
	case "unpack":
		if len(args) != 3 {
			return
		}
		g.transfer(args[1], args[2], args[0], false)
	default:
		g.errf("unknown procedure %s", name)
	}
}

func (g *gen) transfer(unpacked, index, packed ast.Expr, pack bool) {
	g.use(runtime.PartBase)
	off := g.packOff(unpacked, index)
	dst, src := g.asSlice(packed), g.asSlice(unpacked)
	if pack {
		g.line("rtPack(%s, %s, %s, %t)", dst, src, off, g.opt.Range)
		return
	}
	g.line("rtUnpack(%s, %s, %s, %t)", dst, src, off, g.opt.Range)
}

func (g *gen) packOff(arr, index ast.Expr) string {
	v := g.viewOf(arr)
	if v.conf != nil && len(v.bnds) >= 1 {
		lo := g.asIntGo(v.bnds[0].typ, g.boundGo(v.bnds[0]))
		return fmt.Sprintf("(%s)-(%s)", g.asIntExpr(index), lo)
	}
	return g.indexOff(g.arrayBase(arr), index)
}

// asSlice is the Go slice of an array variable. A conformant array is a
// pointer to its first element, so it cannot be sliced as a Go array.
func (g *gen) asSlice(e ast.Expr) string {
	v := g.viewOf(e)
	if v.conf == nil {
		return "(" + g.lvalue(e) + ")[:]"
	}
	g.use(runtime.PartMem)
	if len(v.bnds) < 2 {
		return "nil"
	}
	lo := g.asIntGo(v.bnds[0].typ, g.boundGo(v.bnds[0]))
	hi := g.asIntGo(v.bnds[1].typ, g.boundGo(v.bnds[1]))
	n := fmt.Sprintf("((%s)-(%s)+1)", hi, lo)
	return fmt.Sprintf("unsafe.Slice(%s, %s)", v.place, n)
}

func (g *gen) arrayBase(e ast.Expr) Type {
	t := g.op(e).typ
	if a, ok := t.(*arrayType); ok {
		return a.index
	}
	return integerType
}

func (g *gen) indexOff(index Type, e ast.Expr) string {
	lo, _, ok := ordinalSpan(index)
	if !ok {
		lo = 0
	}
	return g.offset(e, lo)
}

// offset is the zero-based Go index for e when the first index is lo.
func (g *gen) offset(e ast.Expr, lo int64) string {
	lit := e
	if u, ok := lit.(*ast.Unary); ok {
		lit = u.X
	}
	switch lit.(type) {
	case *ast.Int, *ast.Str:
		if v := g.op(e).val; knownInt(v) {
			return g.intLit(v.n - lo)
		}
	}
	v := g.asIntExpr(e)
	switch {
	case lo > 0:
		return v + " - " + g.intLit(lo)
	case lo < 0:
		return v + " + " + g.intLit(-lo)
	default:
		return v
	}
}

func (g *gen) read(s *ast.Read) {
	if o := g.c.callOf[s]; o != nil {
		g.line("%s", g.call(o, s.Vars))
		return
	}
	vars := s.Vars
	file := "rtProgramInput"
	text := true
	var elem Type
	if len(vars) > 0 && isFile(g.op(vars[0]).typ) && g.op(vars[0]).vr {
		ft := g.op(vars[0]).typ
		file = g.filePtr(g.lvalue(vars[0]))
		_, text = ft.(textType)
		if f, ok := ft.(*fileType); ok {
			elem = f.elem
		}
		vars = vars[1:]
	}
	if text {
		g.use(runtime.PartText)
	} else {
		g.use(runtime.PartFile)
	}
	for _, v := range vars {
		dst := g.op(v).typ
		if text {
			switch host(dst) {
			case realType:
				g.line("%s = %s.ReadReal()", g.storeTarget(v), file)
			case charType:
				rhs := g.checked(dst, file+".ReadChar()")
				g.line("%s = %s", g.storeTarget(v), rhs)
			default:
				rhs := g.checked(dst, file+".ReadInt()")
				g.line("%s = %s", g.storeTarget(v), rhs)
			}
			continue
		}
		src := elem
		if src == nil {
			src = dst
		}
		rhs := g.checked(dst, file+".Read()")
		g.line("%s = %s", g.storeTarget(v), g.cast(src, dst, rhs))
	}
	if s.Ln {
		g.line("%s.ReadLn()", file)
	}
}

func (g *gen) write(s *ast.Write) {
	if o := g.c.callOf[s]; o != nil && o.predef == "" {
		var args []ast.Expr
		for _, a := range s.Args {
			args = append(args, a.Value)
		}
		g.line("%s", g.call(o, args))
		return
	}
	args := s.Args
	file := "rtProgramOutput"
	text := true
	var elem Type
	if len(args) > 0 && args[0].Width == nil && args[0].Frac == nil {
		op := g.op(args[0].Value)
		if isFile(op.typ) && op.vr {
			file = g.filePtr(g.lvalue(args[0].Value))
			_, text = op.typ.(textType)
			if f, ok := op.typ.(*fileType); ok {
				elem = f.elem
			}
			args = args[1:]
		}
	}
	if text {
		g.use(runtime.PartText)
	} else {
		g.use(runtime.PartFile)
	}
	for _, a := range args {
		if !text {
			src := g.op(a.Value).typ
			rhs := g.value(a.Value)
			if elem != nil {
				rhs = g.checked(elem, rhs)
				rhs = g.cast(src, elem, rhs)
			}
			g.line("%s.Write(%s)", file, rhs)
			continue
		}
		g.writeArg(file, a)
	}
	if s.Ln {
		g.line("%s.Ln()", file)
	}
}

func (g *gen) writeArg(file string, a ast.WriteArg) {
	w := "-1"
	if a.Width != nil {
		w = g.asIntExpr(a.Width)
	}
	t := g.op(a.Value).typ
	switch {
	case host(t) == integerType:
		g.line("%s.WriteInt(%s, %s)", file, g.value(a.Value), w)
	case host(t) == realType:
		f := "-1"
		if a.Frac != nil {
			f = g.asIntExpr(a.Frac)
		}
		g.line("%s.WriteReal(%s, %s, %s)", file, g.asReal(a.Value), w, f)
	case host(t) == booleanType:
		g.line("%s.WriteBool(%s, %s)", file, g.value(a.Value), w)
	case host(t) == charType:
		g.line("%s.WriteChar(%s, %s)", file, g.value(a.Value), w)
	default:
		if _, ok := stringLen(t); ok {
			if s, ok := a.Value.(*ast.Str); ok {
				g.line("%s.WriteStr(%s, %s)", file, strconv.Quote(s.Value), w)
				return
			}
			g.line("%s.WriteStr(string((%s)[:]), %s)", file, g.value(a.Value), w)
			return
		}
		g.errf("cannot write this value")
	}
}

func (g *gen) predefFun(name string, args []ast.Expr) string {
	one := func() string {
		if len(args) == 0 {
			return "0"
		}
		return g.value(args[0])
	}
	switch name {
	case "abs":
		if len(args) == 1 && host(g.op(args[0]).typ) == integerType {
			g.use(runtime.PartBase)
			return fmt.Sprintf("rtAbsInt(%s, %t)", one(), g.opt.Overflow)
		}
		g.use(runtime.PartReal)
		return "rtAbsReal(" + g.asReal(args[0]) + ")"
	case "sqr":
		if len(args) == 1 && host(g.op(args[0]).typ) == integerType {
			g.use(runtime.PartBase)
			return fmt.Sprintf("rtSqrInt(%s, %t)", one(), g.opt.Overflow)
		}
		g.use(runtime.PartReal)
		return "rtSqrReal(" + g.asReal(args[0]) + ")"
	case "sin":
		g.use(runtime.PartReal)
		return "rtSin(" + g.asReal(args[0]) + ")"
	case "cos":
		g.use(runtime.PartReal)
		return "rtCos(" + g.asReal(args[0]) + ")"
	case "exp":
		g.use(runtime.PartReal)
		return "rtExp(" + g.asReal(args[0]) + ")"
	case "ln":
		g.use(runtime.PartReal)
		return "rtLn(" + g.asReal(args[0]) + ")"
	case "sqrt":
		g.use(runtime.PartReal)
		return "rtSqrt(" + g.asReal(args[0]) + ")"
	case "arctan":
		g.use(runtime.PartReal)
		return "rtArctan(" + g.asReal(args[0]) + ")"
	case "trunc":
		g.use(runtime.PartReal)
		return "rtTrunc(" + g.asReal(args[0]) + ")"
	case "round":
		g.use(runtime.PartReal)
		return "rtRound(" + g.asReal(args[0]) + ")"
	case "ord":
		return g.asIntExpr(args[0])
	case "chr":
		g.use(runtime.PartBase)
		return fmt.Sprintf("rtChr(%s, %t)", g.asIntExpr(args[0]), g.opt.Range)
	case "succ", "pred":
		return g.step(name, args[0])
	case "odd":
		return "((" + g.asIntExpr(args[0]) + ") & 1 != 0)"
	case "eof":
		if len(args) == 0 {
			g.use(runtime.PartText)
		} else {
			g.useFile(g.op(args[0]).typ)
		}
		return g.fileRecv(args, true) + ".Eof()"
	case "eoln":
		if len(args) == 0 {
			g.use(runtime.PartText)
		} else {
			g.useFile(g.op(args[0]).typ)
		}
		return g.fileRecv(args, true) + ".Eoln()"
	default:
		g.errf("unknown function %s", name)
		return "0"
	}
}

func (g *gen) fileRecv(args []ast.Expr, input bool) string {
	if len(args) == 0 {
		if input {
			return "rtProgramInput"
		}
		return "rtProgramOutput"
	}
	return g.lvalue(args[0])
}

// filePtr evaluates a file variable once. Later reads use that pointer,
// so an index in the file expression is not computed again.
func (g *gen) filePtr(expr string) string {
	tmp := g.fresh()
	g.line("%s := &(%s)", tmp, expr)
	return tmp
}

func (g *gen) step(name string, arg ast.Expr) string {
	dir := 1
	if name == "pred" {
		dir = -1
	}
	t := g.op(arg).typ
	lo, hi := "-rtMaxInt", "rtMaxInt"
	// A subrange counts as its host type here: ISO 7185, 6.7.1.
	if l, h, ok := ordinalSpan(host(t)); ok {
		lo, hi = g.intLit(l), g.intLit(h)
	}
	g.use(runtime.PartBase)
	inner := fmt.Sprintf("rtStep(%s, %s, %s, %d, %t)", g.asIntExpr(arg), lo, hi, dir, g.opt.Range)
	return g.fromInt(t, inner)
}

func (g *gen) value(e ast.Expr) string {
	if e == nil {
		return "0"
	}
	if p, ok := e.(*ast.Paren); ok {
		return g.value(p.X)
	}
	op := g.op(e)
	if isSetType(op.typ) || isEmptySet(op.typ) {
		return g.setBits(e)
	}
	switch e := e.(type) {
	case *ast.Int:
		if op.val != nil && op.val.known {
			return strconv.FormatInt(op.val.n, 10)
		}
		return "0"
	case *ast.Real:
		return realLit(e.Text)
	case *ast.Str:
		if len(e.Value) == 1 {
			return charLit(int64(e.Value[0]))
		}
		return g.strLit(e.Value)
	case *ast.Nil:
		return "nil"
	case *ast.Name:
		return g.valueName(e)
	case *ast.Unary:
		x := g.value(e.X)
		if e.Op == "not" {
			return "!(" + x + ")"
		}
		if e.Op == "-" {
			// The smallest integer has no negative, which Go rejects.
			v, neg := g.op(e.X).val, g.op(e).val
			if host(g.op(e.X).typ) == integerType && (g.opt.Overflow || knownInt(v) && (neg == nil || in32(v) && !in32(neg))) {
				g.use(runtime.PartBase)
				return fmt.Sprintf("rtSub(0, %s, %t)", x, g.opt.Overflow)
			}
			return "(-(" + x + "))"
		}
		return "(+(" + x + "))"
	case *ast.Binary:
		return g.binary(e)
	case *ast.CallExpr:
		return g.call(g.c.callOf[e], e.Args)
	case *ast.SetLit:
		return g.setLit(e)
	case *ast.Indexed, *ast.Select, *ast.Deref:
		return g.lvalue(e)
	default:
		g.errf("unknown expression")
		return "0"
	}
}

func (g *gen) valueName(e *ast.Name) string {
	op := g.op(e)
	o := op.obj
	if o == nil {
		return g.valName(e.Ident)
	}
	switch o.kind {
	case kindConst:
		g.noteUse(o)
		if o.block == nil && o.name == "true" {
			return "true"
		}
		if o.block == nil && o.name == "false" {
			return "false"
		}
		if o.block == nil && o.name == "maxint" {
			g.needMax = true
			return "maxint"
		}
		if e, ok := host(o.typ).(*enumType); ok && enumMember(e, o.name) {
			return g.enumGo(e, o.name)
		}
		if o.block == g.prog && g.prog != nil {
			return g.hoist(o.name)
		}
		return g.valName(o.name)
	case kindVar:
		return g.lvalue(e)
	case kindFunc:
		if op.fn {
			return g.resultVar(o)
		}
		if o.predef != "" {
			return g.predefFun(o.predef, nil)
		}
		return g.fnName(o) + "()"
	default:
		if o.kind == kindProc {
			return g.fnName(o)
		}
		return g.valName(o.name)
	}
}

func (g *gen) procArg(n *ast.Name) string {
	op := g.op(n)
	if op.obj != nil && op.obj.predef == "" && (op.obj.kind == kindProc || op.obj.kind == kindFunc) {
		return g.fnName(op.obj)
	}
	return g.valName(n.Ident)
}

func (g *gen) binary(e *ast.Binary) string {
	lt, rt := g.op(e.Left).typ, g.op(e.Right).typ
	if isSetType(lt) || isSetType(rt) || isEmptySet(lt) || isEmptySet(rt) {
		return g.setOp(e)
	}
	ln, lok := stringLen(lt)
	rn, rok := stringLen(rt)
	if lok && rok && ln == rn && (e.Op == "<" || e.Op == ">" || e.Op == "<=" || e.Op == ">=") {
		return g.strCmp(e.Op, e.Left, e.Right)
	}
	// An integer operand is converted when the operation is on reals.
	side := g.value
	if e.Op == "/" || host(lt) == realType || host(rt) == realType {
		side = g.asReal
	}
	l, r := side(e.Left), side(e.Right)
	if e.Op != "/" && (host(lt) == realType || host(rt) == realType) && g.goConst(e.Left) && g.goConst(e.Right) {
		// Go would calculate with the exact values. A variable is rounded.
		g.use(runtime.PartBase)
		l = "rtReal(" + l + ")"
	}
	switch e.Op {
	case "and":
		return g.boolOp("&&", l, r)
	case "or":
		return g.boolOp("||", l, r)
	case "/":
		g.use(runtime.PartBase)
		return fmt.Sprintf("rtQuo(%s, %s)", l, r)
	case "div":
		if d := g.op(e.Right).val; knownInt(d) && d.n == 0 {
			// Go rejects this division even where it is not reached.
			g.use(runtime.PartBase)
			return fmt.Sprintf("rtDivZero(%s)", l)
		} else if g.opt.Overflow && (!knownInt(d) || d.n == -1) {
			g.use(runtime.PartBase)
			return fmt.Sprintf("rtDiv(%s, %s)", l, r)
		}
		return "(" + l + " / " + r + ")"
	case "mod":
		g.use(runtime.PartBase)
		return fmt.Sprintf("rtMod(%s, %s)", l, r)
	case "+", "-", "*":
		if host(lt) == integerType && host(rt) == integerType && (g.opt.Overflow || g.constOverflow(e.Op, e.Left, e.Right)) {
			g.use(runtime.PartBase)
			fn := map[string]string{"+": "Add", "-": "Sub", "*": "Mul"}[e.Op]
			return fmt.Sprintf("rt%s(%s, %s, %t)", fn, l, r, g.opt.Overflow)
		}
		return "(" + l + " " + e.Op + " " + r + ")"
	case "=":
		return "(" + l + " == " + r + ")"
	case "<>":
		return "(" + l + " != " + r + ")"
	case "<", ">", "<=", ">=":
		if host(lt) == booleanType || host(rt) == booleanType {
			g.use(runtime.PartBase)
			return fmt.Sprintf("(rtB2I(%s) %s rtB2I(%s))", l, e.Op, r)
		}
		return "(" + l + " " + e.Op + " " + r + ")"
	default:
		g.errf("unknown operator %s", e.Op)
		return "false"
	}
}

// goConst reports that the Go code of the number e can be a Go constant.
func (g *gen) goConst(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Paren:
		return g.goConst(e.X)
	case *ast.Unary:
		return g.goConst(e.X)
	case *ast.Int, *ast.Real, *ast.Str:
		return true
	case *ast.Name:
		o := g.op(e).obj
		return o != nil && o.kind == kindConst || g.op(e).val != nil
	case *ast.Binary:
		// One on reals has a call in it.
		return host(g.op(e).typ) == integerType && g.goConst(e.Left) && g.goConst(e.Right)
	case *ast.CallExpr:
		return g.op(e).val != nil
	default:
		return false
	}
}

// constOverflow reports that both operands are known integers and the
// operation may not fit in the integer type. The call is not a Go constant,
// so the host compiler does not reject it. The program can be built for a
// machine with 32 bits, where maxint has another value than here.
func (g *gen) constOverflow(op string, left, right ast.Expr) bool {
	l, r := g.op(left).val, g.op(right).val
	if !knownInt(l) || !knownInt(r) {
		return false
	}
	v := intOp(op, l, r)
	return v == nil || !in32(v) || !in32(l) || !in32(r)
}

// in32 reports that v is an integer on every machine.
func in32(v *value) bool {
	return v.n >= math.MinInt32 && v.n <= math.MaxInt32
}

func knownInt(v *value) bool {
	return v != nil && v.known && !v.real
}

func (g *gen) boolOp(op, l, r string) string {
	if !g.opt.CompleteBool {
		return "(" + l + " " + op + " " + r + ")"
	}
	g.use(runtime.PartBase)
	if op == "&&" {
		return "rtAnd(" + l + ", " + r + ")"
	}
	return "rtOr(" + l + ", " + r + ")"
}

func (g *gen) strCmp(op string, l, r ast.Expr) string {
	g.use(runtime.PartBase)
	neg := false
	switch op {
	case ">":
		l, r = r, l
	case "<=":
		l, r = r, l
		neg = true
	case ">=":
		neg = true
	}
	s := fmt.Sprintf("rtStrLess(%s, %s)", g.strSlice(l), g.strSlice(r))
	if neg {
		return "!(" + s + ")"
	}
	return s
}

// strSlice is the bytes of a Pascal string. A literal is not addressable,
// so it is stored in a temporary by taking its address.
func (g *gen) strSlice(e ast.Expr) string {
	for {
		p, ok := e.(*ast.Paren)
		if !ok {
			break
		}
		e = p.X
	}
	if s, ok := e.(*ast.Str); ok {
		return "(&" + g.strLit(s.Value) + ")[:]"
	}
	return "(" + g.value(e) + ")[:]"
}

func (g *gen) setOp(e *ast.Binary) string {
	g.use(runtime.PartBase)
	if e.Op == "in" {
		if s, ok := g.ranges(e.Right); ok {
			return fmt.Sprintf("rtInRanges(%s, %s)", g.asIntExpr(e.Left), s)
		}
		return fmt.Sprintf("rtIn(%s, %s)", g.asIntExpr(e.Left), g.setBits(e.Right))
	}
	l, r := g.setBits(e.Left), g.setBits(e.Right)
	switch e.Op {
	case "+":
		return fmt.Sprintf("rtUnion(%s, %s)", l, r)
	case "*":
		return fmt.Sprintf("rtInter(%s, %s)", l, r)
	case "-":
		return fmt.Sprintf("rtDiff(%s, %s)", l, r)
	case "=":
		return fmt.Sprintf("(%s == %s)", l, r)
	case "<>":
		return fmt.Sprintf("(%s != %s)", l, r)
	case "<=":
		return fmt.Sprintf("rtSubset(%s, %s)", l, r)
	case ">=":
		return fmt.Sprintf("rtSubset(%s, %s)", r, l)
	default:
		g.errf("unknown set operator %s", e.Op)
		return "false"
	}
}

// ranges is the members of a set constructor on the right of in, when one may
// lie outside the ordinals that a set can hold.
func (g *gen) ranges(e ast.Expr) (string, bool) {
	s, ok := unparen(e).(*ast.SetLit)
	if !ok {
		return "", false
	}
	need := false
	var list []string
	for _, el := range s.Elems {
		if lo, hi, known := g.member(el); known {
			need = need || lo <= hi && (lo < 0 || hi > 255)
		} else {
			need = need || host(g.op(el.Low).typ) == integerType
		}
		if el.High == nil {
			list = append(list, "rtOne("+g.asIntExpr(el.Low)+")")
			continue
		}
		list = append(list, "[2]int{"+g.asIntExpr(el.Low)+", "+g.asIntExpr(el.High)+"}")
	}
	return strings.Join(list, ", "), need
}

func (g *gen) member(el *ast.SetElem) (lo, hi int64, ok bool) {
	return memberRange(el, func(e ast.Expr) *value { return g.op(e).val })
}

func (g *gen) setBits(e ast.Expr) string {
	g.use(runtime.PartBase)
	switch e := e.(type) {
	case *ast.Paren:
		return g.setBits(e.X)
	case *ast.SetLit:
		return g.setLit(e)
	case *ast.Binary:
		if e.Op == "+" || e.Op == "-" || e.Op == "*" {
			return g.setOp(e)
		}
	}
	return "rtBits(" + g.lvalue(e) + ")"
}

// setLit is a set constructor. The constant members are a value that is known
// here, and each of the others is a call that adds to it.
func (g *gen) setLit(e *ast.SetLit) string {
	g.use(runtime.PartBase)
	var bits runtime.Bits
	var known []string
	var rest []*ast.SetElem
	for _, el := range e.Elems {
		lo, hi, ok := g.member(el)
		if !ok {
			rest = append(rest, el)
			continue
		}
		text := pascal(el.Low)
		if el.High != nil {
			text += ".." + pascal(el.High)
		}
		bits = runtime.InclRange(bits, int(lo), int(hi))
		known = append(known, text)
	}
	s := bitsLit(bits)
	if len(known) > 0 {
		// Go accepts only UTF-8 in a comment, the program can have any encoding.
		text := strings.Map(func(r rune) rune {
			if r < ' ' || r == '\ufeff' || r == utf8.RuneError {
				return '?'
			}
			return r
		}, strings.Join(known, ", "))
		s += " /* " + strings.ReplaceAll(text, "*/", "* /") + " */"
	}
	for _, el := range rest {
		if el.High == nil {
			s = fmt.Sprintf("rtIncl(%s, %s)", s, g.asIntExpr(el.Low))
			continue
		}
		s = fmt.Sprintf("rtInclRange(%s, %s, %s)", s, g.asIntExpr(el.Low), g.asIntExpr(el.High))
	}
	return s
}

// bitsLit is the Go literal of a set, without the zero words at its end.
func bitsLit(b runtime.Bits) string {
	n := len(b)
	for n > 0 && b[n-1] == 0 {
		n--
	}
	words := make([]string, n)
	for i := range words {
		words[i] = fmt.Sprintf("%#x", b[i])
	}
	return "rtBits{" + strings.Join(words, ", ") + "}"
}

// pascal is a constant member of a set as the program spells it.
func pascal(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Int:
		return e.Text
	case *ast.Str:
		return "'" + strings.ReplaceAll(e.Value, "'", "''") + "'"
	case *ast.Name:
		return e.Ident
	case *ast.Unary:
		return e.Op + pascal(e.X)
	case *ast.Binary:
		return pascal(e.Left) + " " + e.Op + " " + pascal(e.Right)
	case *ast.Paren:
		return "(" + pascal(e.X) + ")"
	default:
		return "?"
	}
}

// storeTarget is the left-hand side of an assignment. Storing a whole
// variable does not count as a use; storing through it does.
func (g *gen) storeTarget(e ast.Expr) string {
	for {
		p, ok := e.(*ast.Paren)
		if !ok {
			break
		}
		e = p.X
	}
	if n, ok := e.(*ast.Name); ok {
		if name, ok := g.bareName(n); ok {
			return name
		}
	}
	return g.lvalue(e)
}

// bareName is the Go name of a whole variable whose assignment is not a use.
func (g *gen) bareName(e *ast.Name) (string, bool) {
	op := g.op(e)
	o := op.obj
	if o == nil || o.withBase != nil || (o.byRef && o.schema == nil) {
		return "", false
	}
	name := g.valName(e.Ident)
	if o.kind == kindVar && o.block == g.prog && g.prog != nil {
		name = g.hoist(o.name)
	}
	return name, true
}

// boundGo is the Go name of a conformant bound, which is a parameter.
func (g *gen) boundGo(b *obj) string {
	g.noteUse(b)
	return g.valName(b.name)
}

func (g *gen) lvalue(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Paren:
		return g.value(e.X)
	case *ast.Name:
		op := g.op(e)
		if op.obj != nil && op.obj.withBase != nil {
			tmp := g.withTmp[op.obj.withBase]
			return tmp + "." + g.goName(op.obj.field)
		}
		g.noteUse(op.obj)
		name := g.valName(e.Ident)
		if op.obj != nil && op.obj.kind == kindVar && op.obj.withBase == nil && op.obj.block == g.prog && g.prog != nil {
			name = g.hoist(op.obj.name)
		}
		if op.obj != nil && op.obj.byRef && op.obj.schema == nil {
			return "(*" + name + ")"
		}
		return name
	case *ast.Indexed:
		return g.viewOf(e).place
	case *ast.Select:
		return g.lvalue(e.Base) + "." + g.goName(e.Field)
	case *ast.Deref:
		base := g.op(e.Base)
		switch base.typ.(type) {
		case textType:
			// The buffer of a text file is filled only when it is needed.
			return "(*" + g.lvalue(e.Base) + ".Cur())"
		case *fileType:
			return g.lvalue(e.Base) + ".Buf"
		default:
			return "(*" + g.lvalue(e.Base) + ")"
		}
	default:
		return g.value(e)
	}
}

type arrView struct {
	place string
	typ   Type
	conf  *confSchema
	bnds  []*obj
}

func (g *gen) viewOf(e ast.Expr) arrView {
	switch e := e.(type) {
	case *ast.Paren:
		return g.viewOf(e.X)
	case *ast.Indexed:
		v := g.viewOf(e.Base)
		for _, ix := range e.Indexes {
			v = g.stepIndex(v, ix)
		}
		return v
	case *ast.Name:
		op := g.op(e)
		if op.obj != nil && op.obj.schema != nil {
			g.noteUse(op.obj)
			return arrView{place: g.valName(e.Ident), typ: op.obj.typ, conf: op.obj.schema, bnds: op.obj.bounds}
		}
		return arrView{place: g.lvalue(e), typ: op.typ}
	default:
		return arrView{place: g.lvalue(e), typ: g.op(e).typ}
	}
}

func (g *gen) stepIndex(v arrView, ix ast.Expr) arrView {
	a, ok := v.typ.(*arrayType)
	if !ok {
		g.errf("indexing a non-array")
		return v
	}
	if v.conf != nil && len(v.bnds) >= 2 {
		g.use(runtime.PartBase | runtime.PartMem)
		lo := g.asIntGo(v.bnds[0].typ, g.boundGo(v.bnds[0]))
		hi := g.asIntGo(v.bnds[1].typ, g.boundGo(v.bnds[1]))
		diff := fmt.Sprintf("rtIdx(%s, %s, %s)", g.asIntExpr(ix), lo, hi)
		stride := g.confStride(a.elem, v.bnds[2:])
		if stride != "1" {
			diff += " * " + stride
		}
		ptr := fmt.Sprintf("rtElem(%s, %s)", v.place, diff)
		if v.conf.nested != nil {
			return arrView{place: ptr, typ: a.elem, conf: v.conf.nested, bnds: v.bnds[2:]}
		}
		return arrView{place: "(*" + ptr + ")", typ: a.elem}
	}
	lo, _, ok := ordinalSpan(a.index)
	if !ok {
		g.errf("array bounds are not static")
		lo = 0
	}
	return arrView{place: v.place + "[" + g.offset(ix, lo) + "]", typ: a.elem}
}

func (g *gen) confStride(t Type, bnds []*obj) string {
	a, ok := t.(*arrayType)
	if !ok || len(bnds) < 2 {
		return "1"
	}
	lo := g.asIntGo(bnds[0].typ, g.boundGo(bnds[0]))
	hi := g.asIntGo(bnds[1].typ, g.boundGo(bnds[1]))
	return fmt.Sprintf("(((%s)-(%s)+1)*(%s))", hi, lo, g.confStride(a.elem, bnds[2:]))
}

// elemsOf is the actual parameter e of a conformant array with that schema:
// a pointer to its first element, and its bounds, which are expressions when
// it is a conformant array itself. An element is what follows the last of in
// the schema, and it can be an array too.
func (g *gen) elemsOf(e ast.Expr, schema *confSchema) (ptr string, dyn []string, nums []int64) {
	if p, ok := e.(*ast.Paren); ok {
		return g.elemsOf(p.X, schema)
	}
	if s, ok := e.(*ast.Str); ok && len(s.Value) != 1 {
		n := len(s.Value)
		return "&(&" + g.strLit(s.Value) + ")[0]", nil, []int64{1, int64(n)}
	}
	v := g.viewOf(e)
	if v.conf != nil {
		for i := 0; i+1 < len(v.bnds); i += 2 {
			dyn = append(dyn,
				g.asIntGo(v.bnds[i].typ, g.boundGo(v.bnds[i])),
				g.asIntGo(v.bnds[i+1].typ, g.boundGo(v.bnds[i+1])))
		}
		return v.place, dyn, nil
	}
	ptr = g.elemPtr(v, schema)
	t := v.typ
	for i := schema.depth(); i > 0; i-- {
		a, ok := t.(*arrayType)
		if !ok {
			break
		}
		lo, hi, ok := ordinalSpan(a.index)
		if !ok {
			g.errf("array bounds are not static")
			lo, hi = 0, 0
		}
		nums = append(nums, lo, hi)
		t = a.elem
	}
	return ptr, nil, nums
}

func (g *gen) cast(src, dst Type, expr string) string {
	if isSetType(dst) {
		return g.goType(dst) + "(" + expr + ")"
	}
	if host(dst) == realType && host(src) == integerType {
		return "float64(" + expr + ")"
	}
	return expr
}

func (g *gen) asReal(e ast.Expr) string {
	v := g.value(e)
	if host(g.op(e).typ) == integerType {
		return "float64(" + v + ")"
	}
	return v
}

func (g *gen) asIntExpr(e ast.Expr) string {
	return g.asIntGo(g.op(e).typ, g.value(e))
}

func (g *gen) asIntGo(t Type, expr string) string {
	switch host(t) {
	case charType:
		return "int(" + expr + ")"
	case booleanType:
		g.use(runtime.PartBase)
		return "rtB2I(" + expr + ")"
	default:
		if _, ok := host(t).(*enumType); ok {
			return "int(" + expr + ")"
		}
		return expr
	}
}

func (g *gen) fromInt(t Type, expr string) string {
	switch host(t) {
	case charType:
		return "uint8(" + expr + ")"
	case booleanType:
		return "(" + expr + " != 0)"
	default:
		if _, ok := host(t).(*enumType); ok {
			return g.goType(host(t)) + "(" + expr + ")"
		}
		if name, ok := g.names[t]; ok && name != "" && host(t) != t {
			return expr
		}
		return expr
	}
}

func (g *gen) boundLit(n int64, t Type) string {
	return g.fromInt(t, g.intLit(n))
}

// intLit is a Go integer literal. The architecture's maxint is written as the
// name maxint so the same source is valid for a 32-bit or a 64-bit int.
func (g *gen) intLit(n int64) string {
	max := int64(^uint(0) >> 1)
	switch n {
	case max:
		g.needMax = true
		return "maxint"
	case -max:
		g.needMax = true
		return "(-maxint)"
	default:
		return strconv.FormatInt(n, 10)
	}
}

func (g *gen) strLit(s string) string {
	g.strs[len(s)] = true
	var b strings.Builder
	fmt.Fprintf(&b, "str%d{", len(s))
	for i := 0; i < len(s); i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(charLit(int64(s[i])))
	}
	b.WriteByte('}')
	return b.String()
}

func realLit(text string) string {
	if strings.ContainsAny(text, ".eE") {
		return text
	}
	return text + ".0"
}

func charLit(n int64) string {
	if n >= 32 && n < 127 && n != '\\' && n != '\'' {
		return fmt.Sprintf("'%c'", rune(n))
	}
	return fmt.Sprintf("uint8(%d)", n)
}

func (g *gen) op(e ast.Expr) operand {
	if e == nil {
		return operand{typ: invalid}
	}
	if op, ok := g.c.raw[e]; ok {
		return op
	}
	return operand{typ: invalid}
}

func (g *gen) typ(t ast.Type) Type {
	if t == nil {
		return invalid
	}
	if got, ok := g.c.typeOf[t]; ok {
		return got
	}
	return invalid
}

// depth is the number of index types in the schema.
func (s *confSchema) depth() int {
	n := 0
	for ; s != nil; s = s.nested {
		n++
	}
	return n
}

// leaf is the type of the elements.
func (s *confSchema) leaf() Type {
	for s.nested != nil {
		s = s.nested
	}
	return s.elem
}

func isSetType(t Type) bool {
	_, ok := t.(*setType)
	return ok
}

func isEmptySet(t Type) bool {
	_, ok := t.(emptySetType)
	return ok
}

func (g *gen) bindTypes(defs []*ast.TypeDef) {
	if g.names == nil {
		g.names = map[Type]string{}
	}
	for _, d := range defs {
		t := g.typ(d.Type)
		name := g.goName(d.Name)
		if madeName(d.Name) {
			name += "_t"
		}
		name = g.unique(name)
		if n, ok := stringLen(t); ok {
			g.strs[n] = true
			g.aliases = append(g.aliases, fmt.Sprintf("%s = str%d", name, n))
			g.names[t] = fmt.Sprintf("str%d", n)
			continue
		}
		if _, ok := t.(*subrangeType); ok {
			g.names[t] = name
			g.aliases = append(g.aliases, fmt.Sprintf("%s = %s", name, g.goType(host(t))))
			continue
		}
		if !nominal(t) {
			g.aliases = append(g.aliases, fmt.Sprintf("%s = %s", name, g.basicGo(t)))
			continue
		}
		if prev, ok := g.names[t]; ok {
			g.aliases = append(g.aliases, fmt.Sprintf("%s = %s", name, prev))
			continue
		}
		g.names[t] = name
		g.queue = append(g.queue, t)
	}
}

func nominal(t Type) bool {
	switch t.(type) {
	case *enumType, *arrayType, *recordType, *setType, *fileType, *pointerType:
		return true
	default:
		return false
	}
}

// declTypes writes every Pascal type at package scope. Inside a function,
// a type group cannot refer to a type declared later in that same group.
func (g *gen) declTypes() string {
	if len(g.queue) == 0 && len(g.aliases) == 0 {
		return ""
	}
	type enumBind struct {
		name string
		e    *enumType
	}
	var enums []enumBind
	var b strings.Builder
	b.WriteString("type (\n")
	for len(g.queue) > 0 {
		t := g.queue[0]
		g.queue = g.queue[1:]
		fmt.Fprintf(&b, "\t%s %s\n", g.names[t], g.underlying(t))
		if e, ok := t.(*enumType); ok {
			enums = append(enums, enumBind{g.names[t], e})
		}
	}
	for _, a := range g.aliases {
		fmt.Fprintf(&b, "\t%s\n", a)
	}
	g.aliases = nil
	b.WriteString(")\n\n")
	for _, e := range enums {
		if len(e.e.names) == 0 {
			continue
		}
		b.WriteString("const (\n")
		for i, n := range e.e.names {
			if i == 0 {
				fmt.Fprintf(&b, "\t%s %s = iota\n", g.enumGo(e.e, n), e.name)
				continue
			}
			fmt.Fprintf(&b, "\t%s\n", g.enumGo(e.e, n))
		}
		b.WriteString(")\n\n")
	}
	return b.String()
}

func (g *gen) underlying(t Type) string {
	switch t := t.(type) {
	case *enumType:
		return "int64"
	case *arrayType:
		n := 0
		if lo, hi, ok := ordinalSpan(t.index); !ok {
			g.errf("array bounds are not static")
		} else if size, fit := fitLen(lo, hi); !fit {
			g.errf("array size too large")
		} else {
			n = size
		}
		return fmt.Sprintf("[%d]%s", n, g.goType(t.elem))
	case *recordType:
		if len(t.fields) == 0 {
			return "struct{}"
		}
		var b strings.Builder
		b.WriteString("struct {\n")
		for _, f := range t.fields {
			fmt.Fprintf(&b, "%s %s\n", g.goName(f.name), g.goType(f.typ))
		}
		b.WriteString("}")
		return b.String()
	case *setType:
		g.use(runtime.PartBase)
		return "rtBits"
	case *fileType:
		g.use(runtime.PartFile)
		return fmt.Sprintf("struct{ rtFile[%s] }", g.goType(t.elem))
	case *pointerType:
		if t.base == nil {
			g.errf("unresolved pointer")
			return "*byte"
		}
		return "*" + g.goType(t.base)
	default:
		return g.basicGo(t)
	}
}

func (g *gen) goType(t Type) string {
	if t == nil || isInvalid(t) {
		return "int"
	}
	if n, ok := stringLen(t); ok {
		g.strs[n] = true
		return fmt.Sprintf("str%d", n)
	}
	if name, ok := g.names[t]; ok {
		return name
	}
	switch t.(type) {
	case *enumType, *arrayType, *recordType, *setType, *fileType, *pointerType:
		if _, ok := t.(*setType); ok {
			g.use(runtime.PartBase)
		}
		if _, ok := t.(*fileType); ok {
			g.use(runtime.PartFile)
		}
		name := fmt.Sprintf("_T%d", g.tn)
		g.tn++
		name = g.unique(name)
		g.names[t] = name
		g.queue = append(g.queue, t)
		return name
	case *subrangeType:
		return g.goType(host(t))
	default:
		return g.basicGo(t)
	}
}

func (g *gen) basicGo(t Type) string {
	switch host(t) {
	case integerType:
		return "int"
	case realType:
		return "float64"
	case booleanType:
		return "bool"
	case charType:
		return "uint8"
	}
	if _, ok := t.(textType); ok {
		g.use(runtime.PartText)
		return "rtText"
	}
	return "int"
}

// unique keeps two Pascal types that share a spelling from declaring the
// same Go name. Nested routines can reuse a type name from an outer scope.
func (g *gen) unique(name string) string {
	if g.taken == nil {
		g.taken = map[string]bool{}
	}
	n := name
	for g.taken[n] {
		n += "_"
	}
	g.taken[n] = true
	return n
}

type enumKey struct {
	e *enumType
	n string
}

func enumMember(e *enumType, name string) bool {
	for _, n := range e.names {
		if n == name {
			return true
		}
	}
	return false
}

// enumGo is the Go name of an enumeration constant. Two enumerations can
// reuse a spelling, so the name is chosen once per enumeration.
func (g *gen) enumGo(e *enumType, name string) string {
	g.noteEnum(e)
	if g.enumName == nil {
		g.enumName = map[enumKey]string{}
	}
	k := enumKey{e, name}
	if s, ok := g.enumName[k]; ok {
		return s
	}
	s := g.unique(g.goName(name))
	g.enumName[k] = s
	return s
}

// noteEnum queues an enumeration that is not a named type, such as the base
// of set of (heart, diamond, spade, club), so its constants are declared.
func (g *gen) noteEnum(e *enumType) {
	if e == nil {
		return
	}
	if g.names == nil {
		g.names = map[Type]string{}
	}
	if _, ok := g.names[e]; ok {
		return
	}
	g.names[e] = g.unique("_enum")
	g.queue = append(g.queue, e)
}

// valName is the Go name of a variable, constant, parameter or routine. In
// Pascal it can hide a type that the Go code still names, as in new(p), so
// it never has the name of a type. No Pascal name has an underscore, and the
// other names made here end in one, so the result is not in use.
func (g *gen) valName(s string) string {
	if g.typeNames[s] || madeName(s) {
		return s + "_v"
	}
	return g.goName(s)
}

// madeName reports a name that the Go code itself declares.
func madeName(s string) bool {
	return s == "maxint" || stringType.MatchString(s)
}

// stringType is the name of a Go type for the strings of one length.
var stringType = regexp.MustCompile(`^str[0-9]+$`)

// noteTypeNames collects the name of every type in the program.
func (g *gen) noteTypeNames(defs []*ast.TypeDef, rs []ast.Routine) {
	for _, d := range defs {
		g.typeNames[d.Name] = true
	}
	for _, r := range rs {
		switch r := r.(type) {
		case *ast.Proc:
			g.noteTypeNames(r.Types, r.Routines)
		case *ast.Func:
			g.noteTypeNames(r.Types, r.Routines)
		}
	}
}

func (g *gen) goName(s string) string {
	n := s
	for reserved[n] {
		n += "_"
	}
	return n
}

var reserved = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true,
	"default": true, "defer": true, "else": true, "fallthrough": true, "for": true,
	"func": true, "go": true, "goto": true, "if": true, "import": true,
	"interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
	"any": true, "bool": true, "byte": true, "comparable": true,
	"complex64": true, "complex128": true, "error": true, "false": true,
	"float32": true, "float64": true, "int": true, "int8": true, "int16": true,
	"int32": true, "int64": true, "rune": true, "string": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true,
	"uintptr": true, "true": true,
	"append": true, "cap": true, "clear": true, "close": true, "complex": true,
	"copy": true, "delete": true, "imag": true, "len": true, "make": true,
	"max": true, "min": true, "new": true, "panic": true, "print": true,
	"println": true, "real": true, "recover": true, "nil": true, "iota": true,
	"rt": true, "unsafe": true, // unsafe is used in the program itself
}
