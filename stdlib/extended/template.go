package extended

import (
	"text/template"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func XgoExecuteTemplate(handle any, write func([]byte) (int, error), name string, data any) error {
	v, err := ixgo2.NativeValue(data, nil)
	if err != nil {
		return err
	}
	return handle.(*template.Template).ExecuteTemplate(writeFunc(write), name, v)
}
