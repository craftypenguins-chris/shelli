package daemon

import "time"

type SessionState string

const (
	StateRunning SessionState = "running"
	StateStopped SessionState = "stopped"
)

type SessionMeta struct {
	Profile *ProfileDefaults `json:"profile,omitempty"`
	Managed bool `json:"managed,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	ExpectedHost string `json:"expected_host,omitempty"`
	ExpectedUser string `json:"expected_user,omitempty"`
	Name      string       `json:"name"`
	Command   string       `json:"command"`
	PID       int          `json:"pid"`
	State     SessionState `json:"state"`
	CreatedAt time.Time    `json:"created_at"`
	StoppedAt *time.Time   `json:"stopped_at,omitempty"`
	StopReason string `json:"stop_reason,omitempty"`
	LauncherExitCode *int `json:"launcher_exit_code,omitempty"`
	ReadPos   int64            `json:"read_pos"`
	OutputDropped int64 `json:"output_dropped,omitempty"`
	ReadDropped int64 `json:"read_dropped,omitempty"`
	CursorDropped map[string]int64 `json:"cursor_dropped,omitempty"`
	Cursors   map[string]int64 `json:"cursors,omitempty"`
	Cols      int              `json:"cols"`
	Rows      int          `json:"rows"`
	TUIMode   bool         `json:"tui_mode,omitempty"`
}

// CursorRead advances exactly through the bytes returned from a single
// storage snapshot. Position is relative to the currently retained history.
type CursorRead struct {
	Data []byte
	Position int64
	DroppedBytes int64
}

func cursorPosition(meta *SessionMeta,cursor string) (int64,int64) {
	if cursor=="" { return meta.ReadPos,meta.ReadDropped }
	if pos,ok:=meta.Cursors[cursor]; ok { return pos,meta.CursorDropped[cursor] }
	return 0,meta.OutputDropped
}

func advanceCursor(meta *SessionMeta,cursor string,pos int64) {
	if cursor=="" { meta.ReadPos=pos; meta.ReadDropped=0; return }
	if meta.Cursors==nil { meta.Cursors=make(map[string]int64) }
	meta.Cursors[cursor]=pos
	delete(meta.CursorDropped,cursor)
}

func resetCursors(meta *SessionMeta) {
	meta.ReadPos=0; meta.Cursors=nil; meta.OutputDropped=0; meta.ReadDropped=0; meta.CursorDropped=nil
}

type OutputStorage interface {
	ReadNew(session,cursor string) (CursorRead,error)
	Append(session string, data []byte) error
	ReadFrom(session string, offset int64) ([]byte, error)
	ReadAll(session string) ([]byte, error)
	Size(session string) (int64, error)
	Clear(session string) error

	Create(session string, meta *SessionMeta) error
	Delete(session string) error
	Exists(session string) bool

	LoadMeta(session string) (*SessionMeta, error)
	SaveMeta(session string, meta *SessionMeta) error
	UpdateMeta(session string, fn func(meta *SessionMeta)) error
	ListSessions() ([]string, error)
}
