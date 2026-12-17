//go:build go1.27

// Package options holds the option type shared by both JSON script packages.
package options

type Option struct{ Native, Codec any }

// Args places the primary input before the options. The host adapters
// receive the combined slice as one argument and keep the other for dst.
func Args(input any, opts []*Option) []any {
	return appendNative([]any{input}, opts)
}

func Native(opts []*Option) []any { return appendNative(nil, opts) }

func appendNative(args []any, opts []*Option) []any {
	for _, opt := range opts {
		if opt != nil && opt.Native != nil {
			args = append(args, opt.Native)
		}
	}
	return args
}
