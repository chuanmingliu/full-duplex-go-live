// Package quotetrace stores quotation protocol milestones beside private Journal data.
package quotetrace

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type Event struct {
	At      time.Time `json:"at"`
	Stage   string    `json:"stage"`
	Scope   string    `json:"scope"`
	Request string    `json:"request,omitempty"`
	Detail  string    `json:"detail,omitempty"`
}

func path(dir, call, session string) string {
	return filepath.Join(dir, fmt.Sprintf("%x.jsonl", sha256.Sum256([]byte(call+"\x00"+session))))
}
func Append(dir, call, session string, e Event) error {
	if dir == "" || call == "" || session == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path(dir, call, session), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(e)
	return errors.Join(err, f.Close())
}
func Read(dir, call, session string) ([]Event, error) {
	f, err := os.Open(path(dir, call, session))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var events []Event
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		var e Event
		if json.Unmarshal(scan.Bytes(), &e) == nil && !e.At.IsZero() && e.Stage != "" {
			events = append(events, e)
		}
	}
	return events, scan.Err()
}
