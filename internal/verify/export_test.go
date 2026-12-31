package verify

// Interrupted is Folder, with something happening after the files were checked and before they are used.
func Interrupted(path, seal string, between func()) *Report {
	r := &Report{}
	if e := r.open(path, seal); e != nil {
		defer e.close()
		between()
		r.contents(e)
	}
	return r
}
