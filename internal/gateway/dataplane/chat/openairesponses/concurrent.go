package openairesponses

// Preserve input order on success and report the first failure while other tasks finish.
func concurrentMap[T, R any](inputs []T, fn func(T) (R, error)) ([]R, error) {
	results := make([]R, len(inputs))
	done := make(chan error, len(inputs))
	for i, input := range inputs {
		go func() {
			value, err := fn(input)
			results[i] = value
			done <- err
		}()
	}
	for range inputs {
		if err := <-done; err != nil {
			return nil, err
		}
	}
	return results, nil
}
