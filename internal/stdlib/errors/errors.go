// Package errors traverses error trees across script and native values.
package errors

import "reflect"

var nativeUnwrap func(error) error
var nativeChildren func(error) []any
var nativeIs func(error, error) bool

type joined struct{ causes []error }

func Join(errs ...error) error {
	var causes []error
	for _, err := range errs {
		if err != nil {
			causes = append(causes, err)
		}
	}
	if len(causes) == 0 {
		return nil
	}
	return &joined{causes}
}

func (e *joined) Unwrap() []error { return e.causes }
func (e *joined) Error() string {
	msg := []byte(e.causes[0].Error())
	for _, err := range e.causes[1:] {
		msg = append(msg, '\n')
		msg = append(msg, err.Error()...)
	}
	return string(msg)
}

func Unwrap(err error) error {
	if w, ok := err.(interface{ Unwrap() error }); ok {
		return w.Unwrap()
	}
	return nativeUnwrap(err)
}

// Single wrappers advance in place; only branches require recursion.
func walk(err error, match func(error) bool) bool {
	for err != nil {
		if match(err) {
			return true
		}
		if w, ok := err.(interface{ Unwrap() []error }); ok {
			for _, child := range w.Unwrap() {
				if walk(child, match) {
					return true
				}
			}
			return false
		}
		if w, ok := err.(interface{ Unwrap() error }); ok {
			err = w.Unwrap()
			continue
		}
		for _, v := range nativeChildren(err) {
			if child, ok := v.(error); ok && walk(child, match) {
				return true
			}
		}
		err = nativeUnwrap(err)
	}
	return false
}

func Is(err, target error) bool {
	if err == nil || target == nil {
		return err == target
	}
	comparable := reflect.TypeOf(target).Comparable()
	return walk(err, func(e error) bool {
		if comparable && e == target {
			return true
		}
		if x, ok := e.(interface{ Is(error) bool }); ok {
			return x.Is(target)
		}
		return nativeIs(e, target)
	})
}

func As(err error, target any) bool {
	if err == nil {
		return false
	}
	v := reflect.ValueOf(target)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		panic("errors: target must be a non-nil pointer")
	}
	dst := v.Elem()
	if dst.Kind() != reflect.Interface && !dst.Type().Implements(reflect.TypeFor[error]()) {
		panic("errors: target must point to an error type or interface")
	}
	return walk(err, func(e error) bool {
		src := reflect.ValueOf(e)
		if src.Type().AssignableTo(dst.Type()) {
			dst.Set(src)
			return true
		}
		x, ok := e.(interface{ As(any) bool })
		return ok && x.As(target)
	})
}

func AsType[E error](err error) (E, bool) {
	var result E
	ok := walk(err, func(e error) bool {
		if x, match := e.(E); match {
			result = x
			return true
		}
		if x, match := e.(interface{ As(any) bool }); match {
			// Do not publish writes from an unsuccessful custom match.
			var candidate E
			if x.As(&candidate) {
				result = candidate
				return true
			}
		}
		return false
	})
	return result, ok
}
