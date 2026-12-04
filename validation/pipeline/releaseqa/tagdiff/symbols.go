package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"sort"
	"strings"
)

// Symbol is one exported top-level declaration added, removed or modified in a file.
type Symbol struct {
	File      string `json:"file"`
	Package   string `json:"package"`
	Kind      string `json:"kind"`
	Receiver  string `json:"receiver"`
	Name      string `json:"name"`
	Change    string `json:"change"`
	Component string `json:"component"`
}

type decl struct {
	kind, receiver, name, src string
}

// exportedDecls parses Go source and returns its exported top-level decls keyed by kind/receiver/name.
// Comments are not parsed, so comment-only edits do not count as modifications.
func exportedDecls(src string) (string, map[string]decl, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return "", nil, err
	}
	decls := map[string]decl{}
	add := func(kind, recv, name string, node any) {
		if !ast.IsExported(name) || (recv != "" && !ast.IsExported(recv)) {
			return
		}
		var b bytes.Buffer
		_ = printer.Fprint(&b, fset, node)
		decls[kind+"\x00"+recv+"\x00"+name] = decl{kind, recv, name, dropBlankLines(b.String())}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				add("func", "", d.Name.Name, d)
			} else if len(d.Recv.List) == 1 {
				add("method", receiverName(d.Recv.List[0].Type), d.Name.Name, d)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					add("type", "", s.Name.Name, s)
				case *ast.ValueSpec:
					kind := "var"
					if d.Tok == token.CONST {
						kind = "const"
					}
					for _, n := range s.Names {
						add(kind, "", n.Name, s)
					}
				}
			}
		}
	}
	return f.Name.Name, decls, nil
}

func receiverName(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// dropBlankLines removes empty lines left where comments were, so they do not register as changes.
func dropBlankLines(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// diffSymbols compares exported decls of the base and head versions of one file.
// An empty source means the file does not exist on that side.
func diffSymbols(file, component, baseSrc, headSrc string) ([]Symbol, error) {
	var pkg string
	oldDecls, newDecls := map[string]decl{}, map[string]decl{}
	var err error
	if baseSrc != "" {
		if pkg, oldDecls, err = exportedDecls(baseSrc); err != nil {
			return nil, err
		}
	}
	if headSrc != "" {
		if pkg, newDecls, err = exportedDecls(headSrc); err != nil {
			return nil, err
		}
	}
	var res []Symbol
	emit := func(d decl, change string) {
		res = append(res, Symbol{File: file, Package: pkg, Kind: d.kind, Receiver: d.receiver, Name: d.name, Change: change, Component: component})
	}
	for k, n := range newDecls {
		if o, ok := oldDecls[k]; !ok {
			emit(n, "added")
		} else if o.src != n.src {
			emit(n, "modified")
		}
	}
	for k, o := range oldDecls {
		if _, ok := newDecls[k]; !ok {
			emit(o, "removed")
		}
	}
	return res, nil
}

func sortSymbols(s []Symbol) {
	sort.Slice(s, func(i, j int) bool {
		a, b := s[i], s[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Receiver != b.Receiver {
			return a.Receiver < b.Receiver
		}
		return a.Name < b.Name
	})
}
