package gateway

import "fmt"

func guarded(run func()) (out error) {
	defer func() {
		if err := recover(); err != nil {
			out = fmt.Errorf("job crashed: %v", err)
		}
	}()
	run()
	return nil
}

func toError(err any) error {
	if e, ok := err.(error); ok {
		return e
	}
	return fmt.Errorf("%v", err)
}

func describe(panicErr any) error {
	return fmt.Errorf("worker stopped: %v", panicErr)
}

func panicToError(v any, out *[]error) {
	err := v
	*out = append(*out, fmt.Errorf("unexpected panic: %v", err))
}
