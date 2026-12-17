package template

import "io"

func (t *Template) Execute(w io.Writer, data any) error { return t.ExecuteTemplate(w, t.Name(), data) }
func (t *Template) ExecuteTemplate(w io.Writer, name string, data any) error {
	return XgoExecuteTemplate(t.XgoNative(), w.Write, name, data)
}
