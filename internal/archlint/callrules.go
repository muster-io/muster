// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build lint

package archlint

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

const (
	loadMode = packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo

	httpPkg    = "net/http"
	httpSuffix = "; HTTP clients and transports come only from internal/outbound"

	wsPkg    = "github.com/coder/websocket"
	wsSuffix = "; WebSocket connections come only from internal/outbound (outbound.DialWebSocket)"
)

var (
	httpDefaults = []string{"DefaultClient", "DefaultTransport"}
	httpFuncs    = []string{"Get", "Post", "Head", "PostForm"}
	// wsFuncs open a WebSocket connection; the server side, websocket.Accept, is never reported.
	wsFuncs = []string{"Dial"}
)

// checkGo runs the Go part of rule 2 (imports of the generated groups queries), rule 3 (messenger sends and edits, and
// notifications through a Notification gateway) and rule 4 (HTTP clients and transports, and WebSocket dials) over the
// non-test files of the module, the code behind the lint build tag included.
func checkGo(root string, cfg Config) ([]Diagnostic, error) {
	pkgs, err := packages.Load(&packages.Config{
		Mode:       loadMode,
		Dir:        root,
		Env:        append(os.Environ(), "GOWORK=off"),
		BuildFlags: []string{"-tags=lint"},
	}, "./...")
	if err != nil {
		return nil, fmt.Errorf("load packages: %w", err)
	}
	var errs []error
	for _, p := range pkgs {
		for _, e := range p.Errors {
			errs = append(errs, e)
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("load packages: %w", errors.Join(errs...))
	}
	var adapters []*adapter
	for _, ac := range []MessengerConfig{cfg.Messenger, cfg.Gateway, cfg.DirectMessenger} {
		a, err := findAdapter(pkgs, cfg.Module, ac)
		if err != nil {
			return nil, err
		}
		if a != nil {
			adapters = append(adapters, a)
		}
	}
	var diags []Diagnostic
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			rel, ok := relPath(root, p.Fset.File(f.FileStart).Name())
			if !ok || strings.HasSuffix(rel, "_test.go") {
				continue
			}
			c := &goFile{pkg: p, rel: rel}
			if !inDir(rel, cfg.GroupsDir) {
				c.checkGroupImports(f, cfg)
			}
			for _, a := range adapters {
				if !slices.Contains(a.cfg.AllowedFiles, rel) {
					c.adapters = append(c.adapters, a)
				}
			}
			c.checkHTTP = !slices.ContainsFunc(cfg.HTTPExempt, func(dir string) bool { return inDir(rel, dir) })
			c.inspect(f)
			diags = append(diags, c.diags...)
		}
	}
	return diags, nil
}

func relPath(root, name string) (string, bool) {
	rel, err := filepath.Rel(root, name)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

type adapter struct {
	// sigs maps the name of each send and edit method to its signature.
	sigs map[string]string
	cfg  MessengerConfig
}

// findAdapter returns the interface of rule 3 that ac names, the messenger adapter or the Notification gateway, or nil
// while its package does not exist yet. A package without the configured interface is an error, so a rename cannot
// switch the rule off silently.
func findAdapter(pkgs []*packages.Package, module string, ac MessengerConfig) (*adapter, error) {
	pkgPath := module + "/" + ac.Package
	i := slices.IndexFunc(pkgs, func(p *packages.Package) bool { return p.PkgPath == pkgPath })
	if i < 0 {
		return nil, nil
	}
	obj, ok := pkgs[i].Types.Scope().Lookup(ac.Interface).(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("rule 3: %s has no type %s; update the interface in the lint configuration",
			ac.Package, ac.Interface)
	}
	iface, ok := obj.Type().Underlying().(*types.Interface)
	if !ok {
		return nil, fmt.Errorf("rule 3: %s.%s is not an interface", ac.Package, ac.Interface)
	}
	sigs := map[string]string{}
	for m := range iface.Methods() {
		sigs[m.Name()] = signatureKey(m.Signature())
	}
	a := &adapter{sigs: map[string]string{}, cfg: ac}
	for _, name := range ac.Methods {
		sig, ok := sigs[name]
		if !ok {
			return nil, fmt.Errorf("rule 3: %s.%s has no method %s; update the interface in the lint configuration",
				ac.Package, ac.Interface, name)
		}
		a.sigs[name] = sig
	}
	return a, nil
}

// matches reports whether fn is a send or an edit of the interface: a method with the name and the signature of one of
// its methods, whatever type it is selected on, so that an interface the caller declares cannot hide the call. The
// signatures are compared as strings, because packages are type-checked one at a time and the same named type may be
// two distinct objects.
func (a *adapter) matches(fn *types.Func) bool {
	sig, ok := a.sigs[fn.Name()]
	return ok && signatureKey(fn.Signature()) == sig
}

func signatureKey(sig *types.Signature) string {
	var b strings.Builder
	for v := range sig.Params().Variables() {
		b.WriteString(types.TypeString(v.Type(), (*types.Package).Path) + ",")
	}
	if sig.Variadic() {
		b.WriteString("...")
	}
	b.WriteString("->")
	for v := range sig.Results().Variables() {
		b.WriteString(types.TypeString(v.Type(), (*types.Package).Path) + ",")
	}
	return b.String()
}

type goFile struct {
	pkg *packages.Package
	rel string
	// adapters are the interfaces of rule 3 whose calls this file may not make.
	adapters  []*adapter
	checkHTTP bool
	diags     []Diagnostic
}

func (c *goFile) report(rule int, pos token.Pos, format string, args ...any) {
	p := c.pkg.Fset.Position(pos)
	c.diags = append(c.diags, Diagnostic{Rule: rule, Path: c.rel, Line: p.Line, Col: p.Column, Message: fmt.Sprintf(format, args...)})
}

// checkGroupImports reports imports of the generated groups queries, or of a package below them, so that the queries
// that write Alert Group tables are called only from the groups package.
func (c *goFile) checkGroupImports(f *ast.File, cfg Config) {
	queries := cfg.Module + "/" + cfg.GroupQueries
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err == nil && (path == queries || strings.HasPrefix(path, queries+"/")) {
			c.report(2, imp.Path.Pos(), "imports %s outside %s; Alert Group tables change only through the groups dispatcher",
				strings.TrimPrefix(path, cfg.Module+"/"), cfg.GroupsDir)
		}
	}
}

func (c *goFile) inspect(f *ast.File) {
	if len(c.adapters) == 0 && !c.checkHTTP {
		return
	}
	info := c.pkg.TypesInfo
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			c.selector(sel, info.Selections[sel])
		}
		if c.checkHTTP {
			c.httpNode(n, info)
		}
		return true
	})
}

// httpNode reports rule 4 constructs other than method selections: references to the package-level defaults and
// helpers, every way to make an http.Client or http.Transport value, and references to the WebSocket dial.
func (c *goFile) httpNode(n ast.Node, info *types.Info) {
	switch n := n.(type) {
	case *ast.Ident:
		c.httpObject(n, info.Uses[n])
	case *ast.CompositeLit:
		if name := httpType(info.TypeOf(n)); name != "" {
			c.report(4, n.Pos(), "http.%s literal%s", name, httpSuffix)
		}
	case *ast.CallExpr:
		id, ok := ast.Unparen(n.Fun).(*ast.Ident)
		if !ok || len(n.Args) != 1 {
			return
		}
		if b, ok := info.Uses[id].(*types.Builtin); ok && b.Name() == "new" {
			if name := httpType(info.TypeOf(n.Args[0])); name != "" {
				c.report(4, n.Pos(), "new(http.%s)%s", name, httpSuffix)
			}
		}
	case *ast.ValueSpec:
		if n.Type == nil {
			return
		}
		if name := httpType(info.TypeOf(n.Type)); name != "" {
			c.report(4, n.Pos(), "variable of type http.%s%s", name, httpSuffix)
		}
	case *ast.StructType:
		for _, field := range n.Fields.List {
			if name := httpType(info.TypeOf(field.Type)); name != "" {
				c.report(4, field.Pos(), "field of type http.%s%s", name, httpSuffix)
			}
		}
	}
}

func (c *goFile) selector(n *ast.SelectorExpr, sel *types.Selection) {
	if sel == nil || sel.Kind() == types.FieldVal {
		return
	}
	name := sel.Obj().Name()
	if fn, ok := sel.Obj().(*types.Func); ok {
		for _, a := range c.adapters {
			if !a.matches(fn) {
				continue
			}
			recv := types.TypeString(sel.Recv(), (*types.Package).Name)
			if strings.HasPrefix(recv, "*") {
				recv = "(" + recv + ")"
			}
			c.report(3, n.Sel.Pos(), "%s.%s %s outside %s (%s)", recv, name, a.cfg.Does, a.cfg.Belongs,
				strings.Join(a.cfg.AllowedFiles, ", "))
		}
	}
	if c.checkHTTP && name == "Clone" && httpType(deref(sel.Recv())) == "Transport" {
		c.report(4, n.Sel.Pos(), "(*http.Transport).Clone%s", httpSuffix)
	}
}

// httpObject reports references to the package-level default client and transport, to the helper functions that use
// them, and to the function that dials a WebSocket connection, called or taken as a value.
func (c *goFile) httpObject(id *ast.Ident, obj types.Object) {
	if obj == nil || obj.Pkg() == nil {
		return
	}
	path := obj.Pkg().Path()
	if (path != httpPkg && path != wsPkg) || obj.Pkg().Scope().Lookup(obj.Name()) != obj {
		return
	}
	if path == wsPkg {
		if _, ok := obj.(*types.Func); ok && slices.Contains(wsFuncs, obj.Name()) {
			c.report(4, id.Pos(), "websocket.%s opens a WebSocket connection%s", obj.Name(), wsSuffix)
		}
		return
	}
	switch obj.(type) {
	case *types.Var:
		if slices.Contains(httpDefaults, obj.Name()) {
			c.report(4, id.Pos(), "http.%s%s", obj.Name(), httpSuffix)
		}
	case *types.Func:
		if slices.Contains(httpFuncs, obj.Name()) {
			c.report(4, id.Pos(), "http.%s uses http.DefaultClient%s", obj.Name(), httpSuffix)
		}
	}
}

// httpType returns "Client" or "Transport" when t is that net/http type, through aliases, and "" otherwise.
func httpType(t types.Type) string {
	if t == nil {
		return ""
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != httpPkg {
		return ""
	}
	if name := named.Obj().Name(); name == "Client" || name == "Transport" {
		return name
	}
	return ""
}

func deref(t types.Type) types.Type {
	if p, ok := t.(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}
