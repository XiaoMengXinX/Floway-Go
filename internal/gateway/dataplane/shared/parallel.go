package shared

// RunBoth returns on the first failure while the other operation continues.
func RunBoth(a, b func() error) error {
	done := make(chan error, 2)
	go func() { done <- a() }()
	go func() { done <- b() }()
	if err := <-done; err != nil {
		return err
	}
	return <-done
}
