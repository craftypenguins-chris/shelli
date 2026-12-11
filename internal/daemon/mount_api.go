package daemon

// ReadOnlyMount is a mounted remote directory. Unmount removes it.
type ReadOnlyMount interface {
	Unmount() error
}
