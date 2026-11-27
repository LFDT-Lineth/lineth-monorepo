package zig

import (
	"embed"
	"io"
	"text/template"
)

// zigTemplateFS holds the Zig source templates of the emitters, one per
// sub-verifier system.
//
//go:embed templates/*.zig.tmpl
var zigTemplateFS embed.FS

// zigTemplates are parsed once at package init; each template is named after
// its file (e.g. "pcs.zig.tmpl").
var zigTemplates = template.Must(template.New("").Funcs(template.FuncMap{
	"bitWords":   bitWords,
	"expr":       exprNodeLiteral,
	"intArray":   intArray,
	"ints":       IntSlice,
	"moduleSize": moduleSizeLiteral,
	"octuplet":   pcsOctupletLiteral,
	"refs":       publicInputRefs,
	"shifts":     intArray,
	"zig":        ZigString,
}).ParseFS(zigTemplateFS, "templates/*.zig.tmpl"))

// executeZigTemplate renders templates/<name>.zig.tmpl with data to w.
func executeZigTemplate(w io.Writer, name string, data any) error {
	return zigTemplates.ExecuteTemplate(w, name+".zig.tmpl", data)
}
