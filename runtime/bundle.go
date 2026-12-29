package runtime

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"path"
	"strings"
)

// Bundle copies the selected pieces of this package into prog, which must be
// a package-main program. Package-level runtime names gain an rt prefix, so rtText
// is this package's Text. prog calls those names directly and does not import
// github.com/leonhardholz/gopas/runtime.
func Bundle(prog string, part Part) (string, error) {
	srcs, cleanup := sources(part)
	if len(srcs) == 0 {
		return prog, nil
	}
	fset := token.NewFileSet()
	user, err := parser.ParseFile(fset, "main.go", prog, parser.ImportsOnly)
	if err != nil {
		return "", err
	}
	if len(user.Imports) > 0 {
		return "", fmt.Errorf("generated program imports %s", user.Imports[0].Path.Value)
	}
	files := make([]*ast.File, 0, len(srcs))
	for i, src := range srcs {
		f, err := parser.ParseFile(fset, fmt.Sprintf("rt%d.go", i), src, parser.SkipObjectResolution)
		if err != nil {
			return "", err
		}
		files = append(files, f)
	}
	if err := prefixNames(fset, files); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, merge(files)); err != nil {
		return "", err
	}
	// The program follows as it is, without its package clause.
	out := buf.String() + "\n" + prog[fset.Position(user.Name.End()).Offset:]
	if cleanup {
		out = injectCleanup(out)
	}
	return out, nil
}

// merge combines the runtime files into one package-main file.
// Imports used by more than one piece appear once.
func merge(files []*ast.File) *ast.File {
	out := &ast.File{Name: ast.NewIdent("main")}
	seen := map[string]bool{}
	var specs []ast.Spec
	var decls []ast.Decl
	for _, f := range files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.IMPORT {
				decls = append(decls, d)
				continue
			}
			for _, s := range gd.Specs {
				im := s.(*ast.ImportSpec)
				if seen[im.Path.Value] {
					continue
				}
				seen[im.Path.Value] = true
				specs = append(specs, im)
			}
		}
	}
	if len(specs) > 0 {
		out.Decls = append(out.Decls, &ast.GenDecl{
			Tok:    token.IMPORT,
			Lparen: specs[0].Pos(),
			Specs:  specs,
			Rparen: specs[len(specs)-1].End(),
		})
	}
	out.Decls = append(out.Decls, decls...)
	return out
}

// injectCleanup removes temporary files when main returns. It comes after a
// deferred rtStop, which ends the program and so has to run last.
func injectCleanup(src string) string {
	i := strings.Index(src, "func main()")
	if i < 0 {
		return src
	}
	j := strings.Index(src[i:], "{")
	if j < 0 {
		return src
	}
	j += i + 1
	if stop := "\n\tdefer rtStop()"; strings.HasPrefix(src[j:], stop) {
		j += len(stop)
	}
	return src[:j] + "\n\tdefer rtCleanup()\n" + src[j:]
}

// prefixNames renames package-level declarations to rtName and updates every
// use of those declarations. The letter after rt is upper case, and a name from
// a Pascal program has none, so the two cannot clash. Methods keep their names.
func prefixNames(fset *token.FileSet, files []*ast.File) error {
	info := &types.Info{
		Defs: make(map[*ast.Ident]types.Object),
		Uses: make(map[*ast.Ident]types.Object),
	}
	// Only the names of this package matter, so the imported ones stay unknown
	// and the errors about them are ignored. To load the real packages, Go has
	// to run its go command, which is slow.
	conf := types.Config{Importer: noImports{}, Error: func(error) {}}
	pkg, _ := conf.Check("runtime", fset, files, info)
	names := map[types.Object]string{}
	taken := map[string]bool{}
	for _, obj := range info.Defs {
		if obj == nil || obj.Parent() != pkg.Scope() {
			continue
		}
		if fn, ok := obj.(*types.Func); ok {
			// Type, not Signature: Signature arrived in Go 1.23.
			sig, _ := fn.Type().(*types.Signature)
			if sig != nil && sig.Recv() != nil {
				continue
			}
		}
		name := "rt" + strings.ToUpper(obj.Name()[:1]) + obj.Name()[1:]
		if taken[name] {
			return fmt.Errorf("two runtime names become %s", name)
		}
		taken[name] = true
		names[obj] = name
	}
	rename := func(id *ast.Ident, obj types.Object) {
		if neu, ok := names[obj]; ok {
			id.Name = neu
		}
	}
	for id, obj := range info.Defs {
		rename(id, obj)
	}
	for id, obj := range info.Uses {
		rename(id, obj)
	}
	return nil
}

// noImports imports every package as an empty one.
type noImports struct{}

func (noImports) Import(name string) (*types.Package, error) {
	pkg := types.NewPackage(name, path.Base(name))
	pkg.MarkComplete()
	return pkg, nil
}

// Imports lists the package names that the runtime may import into a program.
func Imports() []string {
	srcs, _ := sources(^Part(0))
	seen := map[string]bool{}
	var out []string
	for _, src := range srcs {
		f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.ImportsOnly)
		if err != nil {
			panic(err)
		}
		for _, im := range f.Imports {
			name := path.Base(strings.Trim(im.Path.Value, `"`))
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}
