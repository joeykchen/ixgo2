package extended

import (
	"bytes"
	"encoding/xml"
	"reflect"
	"strings"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type xmlBuffer struct {
	bytes.Buffer
	encoder *xml.Encoder
}

func XgoXMLBuffer(prefix, indent string) any {
	b := new(xmlBuffer)
	b.encoder = xml.NewEncoder(b)
	b.encoder.Indent(prefix, indent)
	return b
}

func XgoXMLBytes(buf any) []byte { return buf.(*xmlBuffer).Bytes() }

func XgoXMLWrite(buf, value any, name string) error {
	v, err := ixgo2.NativeValue(value, nil)
	if err != nil {
		return err
	}
	e := buf.(*xmlBuffer).encoder
	// Let encoding/xml honor explicit names (including namespace tags).
	if v == nil || name == "" || reflect.TypeOf(v).Name() == name || hasXMLName(reflect.ValueOf(v)) {
		return e.Encode(v)
	}
	name, _, _ = strings.Cut(name, "[")
	return e.EncodeElement(v, xml.StartElement{Name: xml.Name{Local: name}})
}

func hasXMLName(v reflect.Value) bool {
	if v.Kind() != reflect.Struct {
		return false
	}
	f, ok := v.Type().FieldByName("XMLName")
	if !ok {
		return false
	}
	if tag := f.Tag.Get("xml"); tag != "" && tag != "-" {
		return true
	}
	n, ok := v.FieldByIndex(f.Index).Interface().(xml.Name)
	return ok && n.Local != ""
}
