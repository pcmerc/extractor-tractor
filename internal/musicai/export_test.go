package musicai

// CheckFile lets tests see which addresses are accepted.
func CheckFile(address string) error {
	_, err := New(Address).fileURL(address)
	return err
}
