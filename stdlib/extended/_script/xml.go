package xml

import "reflect"

func Marshal(v any) ([]byte, error) { return MarshalIndent(v, "", "") }

func MarshalIndent(v any, prefix, indent string) ([]byte, error) {
	buf := XgoXMLBuffer(prefix, indent)
	if err := write(buf, reflect.ValueOf(v)); err != nil {
		return nil, err
	}
	return XgoXMLBytes(buf), nil
}

// Capture the declared root before converting script records to native data.
// A collection has a separate root per element, possibly of different types.
func write(buf any, v reflect.Value) error {
	for v.Kind() == reflect.Ptr || v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil
	}
	t := v.Type()
	if (v.Kind() == reflect.Array || v.Kind() == reflect.Slice) && t.Elem().Kind() != reflect.Uint8 {
		for i := 0; i < v.Len(); i++ {
			if err := write(buf, v.Index(i)); err != nil {
				return err
			}
		}
		return nil
	}
	return XgoXMLWrite(buf, v.Interface(), t.Name())
}
