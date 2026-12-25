package vnc

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Resolve the interactive token, never the service account. Looking up the
// name again on this machine excludes domain users with the same short name.
func consoleAccount(session uint32) string {
	if session == 0 || session == ^uint32(0) || windows.WTSGetActiveConsoleSessionId() != session {
		return ""
	}
	owner, err := consoleUser(session)
	if err != nil || owner == nil {
		return ""
	}
	name, _, kind, err := owner.LookupAccount("")
	if err != nil || kind != windows.SidTypeUser {
		return ""
	}
	local := localLoginSID(name)
	if local == nil || !owner.Equals(local) || windows.WTSGetActiveConsoleSessionId() != session {
		return ""
	}
	return name
}

func newConsoleControl(session, pid uint32, eventName string) ConsoleControl {
	path := "\\\\.\\pipe\\" + strings.TrimPrefix(eventName, "Global\\") + "-unlock"
	var token [16]byte
	rand.Read(token[:])
	return func(ctx context.Context, op ConsoleOperation, account string, password []byte) bool {
		if ctx.Err() != nil || windows.WTSGetActiveConsoleSessionId() != session {
			return false
		}
		if op == UnlockAccount || op == Unlock || op == Lock {
			target := localLoginSID(account)
			owner, err := consoleUser(session)
			if err != nil || owner == nil || target == nil || !owner.Equals(target) {
				return false
			}
		}
		timeout := 2 * time.Second
		if op == Unlock {
			timeout = 8 * time.Second
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// DialPipeContext uses SECURITY_ANONYMOUS. Never pass credentials to
		// a pipe unless the server is the same process as the RFB peer.
		conn, err := winio.DialPipeContext(ctx, path)
		if err != nil {
			return false
		}
		defer conn.Close()
		file, ok := conn.(interface{ Fd() uintptr })
		var server uint32
		if !ok || windows.GetNamedPipeServerProcessId(windows.Handle(file.Fd()), &server) != nil || server != pid {
			return false
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		deadline, _ := ctx.Deadline()
		if conn.SetDeadline(deadline) != nil || ctx.Err() != nil || windows.WTSGetActiveConsoleSessionId() != session {
			return false
		}
		// The worker reads exactly one bounded message per connection.
		frame := make([]byte, 1+len(token), 1+len(token)+8+len(account)+len(password))
		frame[0] = byte(op)
		copy(frame[1:], token[:])
		if op == UnlockAccount || op == Unlock {
			frame = binary.BigEndian.AppendUint32(frame, uint32(len(account)))
			frame = append(frame, account...)
		}
		if op == Unlock {
			frame = binary.BigEndian.AppendUint32(frame, uint32(len(password)))
			frame = append(frame, password...)
		}
		defer clear(frame)
		if n, err := conn.Write(frame); err != nil || n != len(frame) {
			return false
		}
		var reply [1]byte
		_, err = io.ReadFull(conn, reply[:])
		return err == nil && ctx.Err() == nil && reply[0] == 1 && windows.WTSGetActiveConsoleSessionId() == session
	}
}
