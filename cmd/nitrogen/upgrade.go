package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/version"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const nitroBase = "github.com/rodrigocelsius/go-nitro"

// v2Import matches a v2 import path: base, module directory, /v2, package.
var v2Import = regexp.MustCompile(`^` + regexp.QuoteMeta(nitroBase) + `(/[\w./-]+?)?/v2((?:/[\w-]+)*)$`)

// coreDirs are the v2 modules that became packages of the core module.
var coreDirs = map[string]string{
	"domain": "domain", "ports": "ports", "usecases": "usecases", "queue": "queue",
	"scheduler": "scheduler", "resilience": "resilience", "pkg/uuid": "uuid", "pkg/convert": "convert",
}

// removedModules have no v3 counterpart.
var removedModules = map[string]string{
	"data/repository": "use sqladapter.StoreFor[T]",
	"adapters/log":    "use log/slog, or app.Logger for the access log",
	"codegen/router":  "removed: the runtime router needs no generated code",
}

// ctxRenames are *nitro.Ctx methods removed in v3 that had an equal twin.
var ctxRenames = map[string]string{
	"BindJSON": "BodyJSON", "QueryIntDefault": "Int", "QueryFloat64Default": "Float",
	"QueryBool": "Bool", "Fasthttp": "FasthttpCtx", "IP": "ClientIP", "QueryInt": "IntE", "QueryFloat64": "FloatE",
}

// removedFacade are nitro.X names with no automatic replacement.
var removedFacade = map[string]string{
	"Contains": "slices.Contains", "OKOrNil": "check errors.Is(err, nitro.ErrNotFound) and return c.OK",
	"GoroutineCount": "runtime.NumGoroutine", "CheckLeaksWithTimeout": "nitro.CheckLeaks(t, d)",
	"RecoverMiddlewareWithDebug": "nitro.RecoverMiddleware(debug)", "DomainHandler": "nitro.Handler",
}

// v3Module maps a v2 module directory ("pkg", "identity/sqlstore") to the v3
// module directory ("." is the framework) and, for core, the package inside it.
func v3Module(dir string) (mod, pkg string) {
	if dir == "" || dir == "pkg" {
		return ".", ""
	}
	if p, ok := coreDirs[dir]; ok {
		return "core", "/" + p
	}
	switch head, _, _ := strings.Cut(dir, "/"); head {
	case "identity", "notify", "webhooks", "billing", "storage":
		return "modules/" + dir, ""
	}
	return dir, ""
}

// v3Import maps a v2 import path to v3.
func v3Import(path string) (string, bool) {
	m := v2Import.FindStringSubmatch(path)
	if m == nil {
		return path, false
	}
	mod, pkg := v3Module(strings.TrimPrefix(m[1], "/"))
	return nitroModulePath(mod) + pkg + m[2], true
}

// runUpgrade rewrites a go-nitro v2 application to v3.
func runUpgrade(args []string) {
	fl := flag.NewFlagSet("upgrade", flag.ExitOnError)
	dir := fl.String("dir", ".", "application (or monorepo) to upgrade")
	dry := fl.Bool("dry-run", false, "list the files that would change, write nothing")
	_ = fl.Parse(args)
	changed, notes, err := upgradeTree(*dir, *dry)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: upgrade: %v\n", err)
		os.Exit(1)
	}
	verb := "updated"
	if *dry {
		verb = "would update"
	}
	for _, f := range changed {
		fmt.Printf("nitrogen: %s %s\n", verb, f)
	}
	fmt.Printf("nitrogen: %s %d files to go-nitro %s\n", verb, len(changed), frameworkVersion)
	for _, n := range notes {
		fmt.Println("nitrogen: review " + n)
	}
	if len(changed) > 0 && !*dry {
		fmt.Println("nitrogen: next: go mod tidy && go vet ./... && go test ./... (guide: docs/guide/migration-v3.md)")
	}
}

func upgradeTree(root string, dry bool) (changed, notes []string, err error) {
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if note := oldGoNote(p); note != "" {
			notes = append(notes, note)
		}
		// Symlinks are skipped: the target may be outside the application.
		if !d.Type().IsRegular() || (name != "go.mod" && filepath.Ext(name) != ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte(nitroBase)) {
			return nil
		}
		var out []byte
		if name == "go.mod" {
			out = []byte(upgradeGoMod(string(src)))
		} else {
			var ns []string
			if out, ns, err = upgradeGoFile(p, src); err != nil {
				return err
			}
			notes = append(notes, ns...)
		}
		if bytes.Equal(out, src) {
			return nil
		}
		changed = append(changed, p)
		if dry {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(p, out, info.Mode().Perm())
	})
	return changed, notes, err
}

var (
	modGoLine    = regexp.MustCompile(`(?m)^go (\d\S*)$`)
	modToolchain = regexp.MustCompile(`(?m)^toolchain (go\S+)\n+`)
	dockerGo     = regexp.MustCompile(`(?m)^FROM\s.*\bgolang:(\d+\.\d+)`)
)

// oldGoNote reports a Dockerfile or go.work that names a Go older than minGo:
// the build would fail, but which image or workspace to use is the
// application's choice.
func oldGoNote(p string) string {
	name := filepath.Base(p)
	re := dockerGo
	switch {
	case name == "go.work":
		re = modGoLine
	case !strings.Contains(strings.ToLower(name), "dockerfile"):
		return ""
	}
	src, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if m := re.FindSubmatch(src); m != nil && version.Compare("go"+string(m[1]), "go"+minGoMinor) < 0 {
		return fmt.Sprintf("%s: names Go %s; go-nitro %s needs Go %s", p, m[1], frameworkVersion, minGoMinor)
	}
	return ""
}

type textEdit struct {
	from, to int
	text     string
}

// upgradeGoFile rewrites imports and renamed Ctx methods, touching only those
// bytes, and reports what needs a person.
func upgradeGoFile(name string, src []byte) ([]byte, []string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}
	off := func(p token.Pos) int { return fset.Position(p).Offset }
	var (
		edits []textEdit
		notes []string
		alias string // name of the facade in this file
	)
	note := func(p token.Pos, format string, a ...any) {
		notes = append(notes, fmt.Sprintf("%s:%d: ", name, fset.Position(p).Line)+fmt.Sprintf(format, a...))
	}
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		m := v2Import.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		dir := strings.TrimPrefix(m[1], "/")
		if why, gone := removedModules[dir]; gone {
			note(im.Pos(), "%s was removed: %s", dir, why)
			continue
		}
		if dir == "pkg" && m[2] == "" {
			alias = "nitro"
			if im.Name != nil {
				alias = im.Name.Name
			}
		}
		next, _ := v3Import(path)
		edits = append(edits, textEdit{off(im.Path.Pos()), off(im.Path.End()), strconv.Quote(next)})
	}
	if alias != "" {
		walkCtxFuncs(f, alias, func(sel *ast.SelectorExpr) {
			next, ok := ctxRenames[sel.Sel.Name]
			if !ok {
				return
			}
			edits = append(edits, textEdit{off(sel.Sel.Pos()), off(sel.Sel.End()), next})
			if next == "IntE" || next == "FloatE" {
				note(sel.Pos(), "%s became %s, which also fails when the parameter is missing", sel.Sel.Name, next)
			}
		})
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == alias && x.Obj == nil {
					if why, gone := removedFacade[sel.Sel.Name]; gone {
						note(sel.Pos(), "%s.%s was removed: %s", alias, sel.Sel.Name, why)
					}
				}
			}
			if kv, ok := n.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok && (k.Name == "OwnerCheck" || k.Name == "TenantScope") {
					if fn, ok := kv.Value.(*ast.FuncLit); ok && len(fn.Type.Params.List) > 0 && !isCtxType(fn.Type.Params.List[0].Type, alias) {
						note(kv.Pos(), "%s now receives *%s.Ctx", k.Name, alias)
					}
				}
			}
			return true
		})
	}
	if len(edits) == 0 {
		return src, notes, nil
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].from > edits[j].from })
	out := append([]byte(nil), src...)
	last := len(src) + 1
	for _, e := range edits {
		if e.from >= last { // the same selector seen twice
			continue
		}
		last = e.from
		out = append(out[:e.from:e.from], append([]byte(e.text), out[e.to:]...)...)
	}
	if pretty, err := format.Source(out); err == nil && isFormatted(src) {
		out = pretty // import order may change with the paths
	}
	return out, notes, nil
}

func isFormatted(src []byte) bool {
	b, err := format.Source(src)
	return err == nil && bytes.Equal(b, src)
}

func isCtxType(t ast.Expr, alias string) bool {
	star, ok := t.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Ctx" {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == alias
}

// walkCtxFuncs calls fn for every x.Method where x is a parameter of type
// *alias.Ctx of an enclosing function (and not a shadowing variable).
func walkCtxFuncs(f *ast.File, alias string, fn func(*ast.SelectorExpr)) {
	params := map[*ast.Object]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if ft, ok := n.(*ast.FuncType); ok && ft.Params != nil {
			for _, p := range ft.Params.List {
				if isCtxType(p.Type, alias) {
					for _, id := range p.Names {
						if id.Obj != nil {
							params[id.Obj] = true
						}
					}
				}
			}
		}
		return true
	})
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Obj != nil && params[x.Obj] {
				fn(sel)
			}
		}
		return true
	})
}

var (
	modRequire = regexp.MustCompile(`^(\s*(?:require\s+)?)(` + regexp.QuoteMeta(nitroBase) + `\S*)\s+v2\.\S+(\s*//.*)?$`)
	modReplace = regexp.MustCompile(`^(\s*(?:replace\s+)?)(` + regexp.QuoteMeta(nitroBase) + `\S*)(\s+v2\.\S+)?\s+=>\s+(\S+)(.*)$`)
)

// upgradeGoMod moves the go-nitro requires and local replaces to v3. Several v2
// modules may map to one (core), so repeated lines are dropped; a direct
// requirement wins over an indirect one.
func upgradeGoMod(src string) string {
	if m := modGoLine.FindStringSubmatch(src); m != nil && version.Compare("go"+m[1], "go"+minGo) < 0 {
		src = modGoLine.ReplaceAllString(src, "go "+minGo)
		if t := modToolchain.FindStringSubmatch(src); t != nil && version.Compare(t[1], "go"+minGo) < 0 {
			src = modToolchain.ReplaceAllString(src, "")
		}
	}
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	required, replaced := map[string]int{}, map[string]bool{}
	for _, line := range lines {
		if m := modRequire.FindStringSubmatch(line); m != nil {
			v := v2Import.FindStringSubmatch(m[2])
			if v == nil {
				out = append(out, line)
				continue
			}
			dir := strings.TrimPrefix(v[1], "/")
			if _, gone := removedModules[dir]; gone {
				continue
			}
			mod, _ := v3Module(dir)
			next := strings.TrimRight(m[1]+nitroModulePath(mod)+" "+frameworkVersion+m[3], " ")
			if at, dup := required[mod]; dup {
				if m[3] == "" && strings.Contains(out[at], "// indirect") {
					out[at] = strings.TrimSpace(strings.Split(out[at], "//")[0])
					if !strings.HasPrefix(out[at], "require") {
						out[at] = "\t" + out[at]
					}
				}
				continue
			}
			required[mod] = len(out)
			out = append(out, next)
			continue
		}
		if m := modReplace.FindStringSubmatch(line); m != nil {
			v := v2Import.FindStringSubmatch(m[2])
			if v == nil {
				out = append(out, line)
				continue
			}
			dir := strings.TrimPrefix(v[1], "/")
			mod, _ := v3Module(dir)
			if _, gone := removedModules[dir]; gone || replaced[mod] {
				continue
			}
			replaced[mod] = true
			target := m[4]
			if strings.HasPrefix(target, ".") || filepath.IsAbs(target) { // a local checkout
				root := strings.TrimSuffix(strings.TrimSuffix(target, "/"), "/"+dir)
				if target = root; mod != "." {
					target = root + "/" + mod
				}
			}
			out = append(out, m[1]+nitroModulePath(mod)+" => "+target+m[5])
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
