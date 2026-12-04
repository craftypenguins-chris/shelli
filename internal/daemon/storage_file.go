package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type FileStorage struct {
	maxHistoryBytes int64
	trimFailed map[string]bool
	dataDir string
	mu      sync.RWMutex
}

func NewFileStorage(dataDir string) (*FileStorage, error) {
	return NewBoundedFileStorage(dataDir,DefaultFileHistoryBytes)
}

func NewBoundedFileStorage(dataDir string,limit int64) (*FileStorage,error) {
	if limit<1 || limit>1024*1024*1024 { return nil,fmt.Errorf("invalid file history limit") }
	if err := EnsurePrivateDir(dataDir); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil { return nil, err }
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".meta") || strings.HasSuffix(name, ".out") {
			if err := ValidateSessionName(strings.TrimSuffix(name, filepath.Ext(name))); err != nil { return nil, err }
			f, err := OpenPrivateFile(filepath.Join(dataDir, name), os.O_RDONLY)
			if err != nil { return nil, err }; f.Close()
		}
	}
	s:=&FileStorage{dataDir:dataDir,maxHistoryBytes:limit,trimFailed:make(map[string]bool)}
	if err:=s.recoverHistory(); err!=nil { return nil,err }
	return s,nil
}

func (s *FileStorage) outputPath(session string) string {
	return filepath.Join(s.dataDir, session+".out")
}

func (s *FileStorage) metaPath(session string) string {
	return filepath.Join(s.dataDir, session+".meta")
}

func (s *FileStorage) Append(session string,data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trimFailed[session] { return fmt.Errorf("history compaction uncertain; restart daemon for recovery") }
	f,err:=OpenPrivateFile(s.outputPath(session),os.O_APPEND|os.O_RDWR)
	if err!=nil { return err }
	defer f.Close()
	info,err:=f.Stat()
	if err!=nil { return err }
	if info.Size()+int64(len(data))>s.maxHistoryBytes {
		err=s.compactLocked(session,f,info.Size(),data)
		if err!=nil { s.trimFailed[session]=true }
		return err
	}
	n,err:=f.Write(data)
	if err==nil && n!=len(data) { err=io.ErrShortWrite }
	return err
}

func (s *FileStorage) ReadFrom(session string, offset int64) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.trimFailed[session] { return nil,fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	f, err := OpenPrivateFile(s.outputPath(session), os.O_RDONLY)
	if err != nil {
		if os.IsNotExist(err) {
			return []byte{}, nil
		}
		return nil, fmt.Errorf("open output file: %w", err)
	}
	defer f.Close()

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek: %w", err)
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read output: %w", err)
	}
	return data, nil
}

func (s *FileStorage) ReadAll(session string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.trimFailed[session] { return nil,fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	data, err := readPrivateFile(s.outputPath(session))
	if err != nil {
		if os.IsNotExist(err) {
			return []byte{}, nil
		}
		return nil, fmt.Errorf("read output: %w", err)
	}
	return data, nil
}

func (s *FileStorage) Size(session string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.trimFailed[session] { return 0,fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	f, err := OpenPrivateFile(s.outputPath(session), os.O_RDONLY)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("stat output: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil { return 0, err }
	return info.Size(), nil
}

func (s *FileStorage) Clear(session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trimFailed[session] { return fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	if _, err := os.Stat(s.metaPath(session)); os.IsNotExist(err) {
		return fmt.Errorf("session %q not found", session)
	}

	if f, err := OpenPrivateFile(s.outputPath(session), os.O_WRONLY|os.O_TRUNC); err != nil {
		if !os.IsNotExist(err) { return fmt.Errorf("truncate output: %w", err) }
	} else { f.Close() }

	meta, err := s.loadMetaLocked(session)
	if err != nil {
		return err
	}
	resetCursors(meta)
	return s.saveMetaLocked(session, meta)
}

func (s *FileStorage) loadMetaLocked(session string) (*SessionMeta, error) {
	data, err := readPrivateFile(s.metaPath(session))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("session %q not found", session)
		}
		return nil, fmt.Errorf("read meta: %w", err)
	}

	var meta SessionMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parse meta: %w", err)
	}
	return &meta, nil
}

func (s *FileStorage) Create(session string, meta *SessionMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	outPath := s.outputPath(session)
	if _, err := os.Stat(outPath); err == nil {
		return fmt.Errorf("session %q already exists", session)
	}

	f, err := OpenPrivateFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL)
	if err != nil {
		return fmt.Errorf("create output file: %w", err)
	}
	f.Close()

	if err:=s.saveMetaLocked(session,meta); err!=nil { _=os.Remove(outPath); return err }
	return nil
}

func (s *FileStorage) Delete(session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trimFailed[session] { return fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	if err:=os.Remove(s.outputPath(session)); err!=nil && !os.IsNotExist(err) { return err }
	if err:=os.Remove(s.metaPath(session)); err!=nil && !os.IsNotExist(err) { return err }
	return nil
}

func (s *FileStorage) Exists(session string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, err := os.Stat(s.metaPath(session))
	return err == nil
}

func (s *FileStorage) LoadMeta(session string) (*SessionMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.trimFailed[session] { return nil,fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	data, err := readPrivateFile(s.metaPath(session))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("session %q not found", session)
		}
		return nil, fmt.Errorf("read meta: %w", err)
	}

	var meta SessionMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parse meta: %w", err)
	}
	return &meta, nil
}

func (s *FileStorage) SaveMeta(session string, meta *SessionMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trimFailed[session] { return fmt.Errorf("history compaction uncertain; restart daemon for recovery") }
	return s.saveMetaLocked(session, meta)
}

func (s *FileStorage) saveMetaLocked(session string, meta *SessionMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal meta: %w", err)
	}

	if err := atomicHistoryFile(s.metaPath(session), data); err != nil {
		return fmt.Errorf("write meta: %w", err)
	}
	return nil
}

func (s *FileStorage) UpdateMeta(session string, fn func(meta *SessionMeta)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trimFailed[session] { return fmt.Errorf("history compaction uncertain; restart daemon for recovery") }

	meta, err := s.loadMetaLocked(session)
	if err != nil {
		return err
	}
	fn(meta)
	return s.saveMetaLocked(session, meta)
}

func (s *FileStorage) ListSessions() ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("read data dir: %w", err)
	}

	var sessions []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".meta") {
			sessions = append(sessions, strings.TrimSuffix(name, ".meta"))
		}
	}
	return sessions, nil
}

func readPrivateFile(path string) ([]byte,error) {
	f,err := OpenPrivateFile(path,os.O_RDONLY)
	if err != nil { return nil,err }
	defer f.Close()
	return io.ReadAll(f)
}

func writePrivateFile(path string, data []byte) error {
	f,err := OpenPrivateFile(path,os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil { return err }
	_,err = f.Write(data)
	closeErr := f.Close()
	if err != nil { return err }
	return closeErr
}

func (s *FileStorage) ReadNew(session,cursor string) (CursorRead,error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trimFailed[session] { return CursorRead{},fmt.Errorf("history compaction uncertain; restart daemon for recovery") }
	meta,err:=s.loadMetaLocked(session)
	if err!=nil { return CursorRead{},err }
	f,err:=OpenPrivateFile(s.outputPath(session),os.O_RDONLY)
	if err!=nil { return CursorRead{},err }
	defer f.Close()
	info,err:=f.Stat()
	if err!=nil { return CursorRead{},err }
	pos,dropped:=cursorPosition(meta,cursor)
	pos=max(0,min(pos,info.Size()))
	if _,err=f.Seek(pos,io.SeekStart); err!=nil { return CursorRead{},err }
	data,err:=io.ReadAll(f)
	if err!=nil { return CursorRead{},err }
	end:=pos+int64(len(data))
	// Avoid rewriting metadata on every empty poll of a known cursor.
	_,known:=meta.Cursors[cursor]
	if len(data)>0 || dropped>0 || (cursor!="" && !known) {
		advanceCursor(meta,cursor,end)
		if err:=s.saveMetaLocked(session,meta); err!=nil { return CursorRead{},err }
	}
	return CursorRead{Data:data,Position:end,DroppedBytes:dropped},nil
}
