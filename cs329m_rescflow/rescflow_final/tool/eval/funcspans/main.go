// Command funcspans prints, for each Go file given, one line per function declaration:
// file<TAB>receiver type (or empty)<TAB>name<TAB>start line<TAB>end line. Parsing only.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
)

func main() {
	fset := token.NewFileSet()
	for _, path := range os.Args[1:] {
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			recv := ""
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				t := fd.Recv.List[0].Type
				if s, ok := t.(*ast.StarExpr); ok {
					t = s.X
				}
				switch x := t.(type) {
				case *ast.Ident:
					recv = x.Name
				case *ast.IndexExpr:
					if id, ok := x.X.(*ast.Ident); ok {
						recv = id.Name
					}
				case *ast.IndexListExpr:
					if id, ok := x.X.(*ast.Ident); ok {
						recv = id.Name
					}
				}
			}
			fmt.Printf("%s\t%s\t%s\t%d\t%d\n", path, recv, fd.Name.Name, fset.Position(fd.Pos()).Line, fset.Position(fd.End()).Line)
		}
	}
}
