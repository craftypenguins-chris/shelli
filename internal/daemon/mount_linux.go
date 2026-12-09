package daemon

import (
	"context"
	"path"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// MountReadOnly serves one remote directory at localDir. The mount stays
// in place when the pinned context changes and returns errors, so the
// directory underneath is not exposed.
func MountReadOnly(client *Client, session, remote, localDir string, guard ShellGuard, instance string, generation int) (ReadOnlyMount, error) {
	zero := time.Duration(0)
	root := &mountDir{m: &mountState{client: client, session: session, guard: guard, instance: instance, generation: generation}, remote: path.Clean(remote)}
	return fs.Mount(localDir, root, &fs.Options{
		EntryTimeout: &zero,
		AttrTimeout: &zero,
		MountOptions: fuse.MountOptions{Name: "shelli", Options: []string{"ro"}},
	})
}

type mountState struct {
	client *Client
	session string
	guard ShellGuard
	instance string
	generation int
}

func (m *mountState) allow() bool {
	st, err := m.client.ManagedContext(m.session)
	if err != nil || st == nil || st.InstanceID != m.instance || st.Generation != m.generation || st.Token != m.guard.Context {
		return false
	}
	switch st.State {
	case "stopped", "uncertain", "unbound", "expired":
		return false
	default:
		return true
	}
}

func (m *mountState) stat(remote string) (*FSMetadata, error) {
	res, err := m.client.Filesystem(m.session, FSRequest{Backend: FSBackendInline, Operation: "stat", Path: []byte(remote), ExpectedInstance: m.instance, ExpectedGeneration: m.generation}, 10, m.guard)
	if err != nil { return nil, err }
	return res.Metadata, nil
}

type mountDir struct {
	fs.Inode
	m *mountState
	remote string
}

var _ = (fs.NodeLookuper)((*mountDir)(nil))
var _ = (fs.NodeReaddirer)((*mountDir)(nil))
var _ = (fs.NodeGetattrer)((*mountDir)(nil))
var _ = (fs.NodeOpendirer)((*mountDir)(nil))

func (d *mountDir) Opendir(ctx context.Context) syscall.Errno {
	if !d.m.allow() { return syscall.EIO }
	return 0
}

func (d *mountDir) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !d.m.allow() { return syscall.EIO }
	out.Mode = syscall.S_IFDIR | 0555
	return 0
}

func (d *mountDir) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !d.m.allow() { return nil, syscall.EIO }
	res, err := d.m.client.Filesystem(d.m.session, FSRequest{Backend: FSBackendInline, Operation: "ls", Path: []byte(d.remote), ExpectedInstance: d.m.instance, ExpectedGeneration: d.m.generation}, 10, d.m.guard)
	if err != nil { return nil, syscall.EIO }
	entries := make([]fuse.DirEntry, 0, len(res.Entries))
	for _, ent := range res.Entries {
		name := string(ent.Name)
		if name == "" || name == "." || name == ".." || path.Base(name) != name { continue }
		mode := uint32(syscall.S_IFREG)
		if ent.Type == "directory" { mode = syscall.S_IFDIR }
		entries = append(entries, fuse.DirEntry{Name: name, Mode: mode})
	}
	return fs.NewListDirStream(entries), 0
}

func (d *mountDir) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !d.m.allow() { return nil, syscall.EIO }
	if name == "" || name == "." || name == ".." || path.Base(name) != name { return nil, syscall.EINVAL }
	remote := path.Join(d.remote, name)
	meta, err := d.m.stat(remote)
	if err != nil { return nil, syscall.ENOENT }
	out.SetAttrTimeout(0)
	out.SetEntryTimeout(0)
	if meta.Type == "directory" {
		out.Mode = syscall.S_IFDIR | 0555
		return d.NewInode(ctx, &mountDir{m: d.m, remote: remote}, fs.StableAttr{Mode: syscall.S_IFDIR}), 0
	}
	if meta.Type != "file" { return nil, syscall.EIO }
	out.Mode = syscall.S_IFREG | 0444
	out.Size = uint64(meta.Size)
	return d.NewInode(ctx, &mountFile{m: d.m, remote: remote}, fs.StableAttr{Mode: syscall.S_IFREG}), 0
}

type mountFile struct {
	fs.Inode
	m *mountState
	remote string
}

var _ = (fs.NodeOpener)((*mountFile)(nil))
var _ = (fs.NodeReader)((*mountFile)(nil))
var _ = (fs.NodeGetattrer)((*mountFile)(nil))
var _ = (fs.NodeWriter)((*mountFile)(nil))

func (f *mountFile) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !f.m.allow() { return syscall.EIO }
	meta, err := f.m.stat(f.remote)
	if err != nil || meta.Type != "file" { return syscall.EIO }
	out.Mode = syscall.S_IFREG | 0444
	out.Size = uint64(meta.Size)
	return 0
}

func (f *mountFile) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !f.m.allow() { return nil, 0, syscall.EIO }
	if flags&(syscall.O_WRONLY|syscall.O_RDWR|syscall.O_APPEND|syscall.O_TRUNC) != 0 { return nil, 0, syscall.EROFS }
	return nil, fuse.FOPEN_DIRECT_IO, 0
}

func (f *mountFile) Write(ctx context.Context, _ fs.FileHandle, _ []byte, _ int64) (uint32, syscall.Errno) {
	return 0, syscall.EROFS
}

func (f *mountFile) Read(ctx context.Context, _ fs.FileHandle, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if !f.m.allow() { return nil, syscall.EIO }
	meta, err := f.m.stat(f.remote)
	if err != nil || meta.Type != "file" || meta.Size > MaxFSInlineFile || off < 0 { return nil, syscall.EIO }
	if off >= meta.Size { return fuse.ReadResultData(nil), 0 }
	want := len(dest)
	if int64(want) > meta.Size-off { want = int(meta.Size - off) }
	buf := make([]byte, 0, want)
	for len(buf) < want {
		n := min(MaxFSRead, want-len(buf))
		part, err := f.m.client.Filesystem(f.m.session, FSRequest{Backend: FSBackendInline, Operation: "read", Path: []byte(f.remote), Offset: off + int64(len(buf)), Length: n, ExpectedInstance: f.m.instance, ExpectedGeneration: f.m.generation}, 10, f.m.guard)
		if err != nil || len(part.Data) != n { return nil, syscall.EIO }
		buf = append(buf, part.Data...)
	}
	return fuse.ReadResultData(buf), 0
}
