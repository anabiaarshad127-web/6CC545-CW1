package app

// Week 10: durable node state under DATA_DIR/state, outside the file store
// root (DATA_DIR/files), so no state file can be served or listed as a file.
//
//	state/node.json        incarnation counter, advanced before the first announcement
//	state/versions.json    versioned catalogue, logical clock and quarantine
//	state/watermarks.json  membership replay watermarks
//
// Every write goes to a temporary file in the same folder, is synced, then
// renamed over the old file and the folder is synced: a crash leaves either
// the old or the new version, never a mixture. A file that exists but does
// not decode stops the node (fail closed).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const maxStateFile = 4 << 20

func stateDir(dataDir string) string { return filepath.Join(dataDir, "state") }

// writeJSONAtomic replaces path with v.
func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// readJSON decodes path into v. It returns os.ErrNotExist (wrapped) if the
// file is absent and a descriptive error if it is unreadable, too large,
// malformed or followed by extra data.
func readJSON(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxStateFile+1))
	if err != nil {
		return err
	}
	if len(data) > maxStateFile {
		return fmt.Errorf("%s is larger than %d bytes", path, maxStateFile)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s is corrupt: %w", path, err)
	}
	if dec.More() {
		return fmt.Errorf("%s is corrupt: trailing data", path)
	}
	return nil
}

type nodeState struct {
	NodeID      string `json:"node_id"`
	Incarnation uint64 `json:"incarnation"`
}

// advanceIncarnation opens the state folder, checks that it belongs to this
// node, increments the incarnation and persists it before returning. A first
// start (no state folder at all) begins at 1. A state folder whose node.json
// is missing while other state exists, or which is corrupt, stops the node.
func advanceIncarnation(dataDir, nodeID string) (uint64, error) {
	dir := stateDir(dataDir)
	_, dirErr := os.Stat(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, fmt.Errorf("create state folder: %w", err)
	}
	// A temporary file left by a crash during a state write is not state.
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".tmp-state-*")); len(leftovers) > 0 {
		for _, f := range leftovers {
			_ = os.Remove(f)
		}
	}
	path := filepath.Join(dir, "node.json")
	var st nodeState
	err := readJSON(path, &st)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if dirErr == nil {
			if entries, _ := os.ReadDir(dir); len(entries) > 0 {
				return 0, fmt.Errorf("state folder %s has no node.json but other state: refusing to start with a reset incarnation", dir)
			}
		}
		st = nodeState{NodeID: nodeID}
	case err != nil:
		return 0, err
	case st.NodeID != nodeID:
		return 0, fmt.Errorf("data folder belongs to %q, not %q", st.NodeID, nodeID)
	case st.Incarnation == 0 || st.Incarnation == ^uint64(0):
		return 0, fmt.Errorf("%s holds an invalid incarnation", path)
	}
	st.Incarnation++
	if err := writeJSONAtomic(path, st); err != nil {
		return 0, fmt.Errorf("persist incarnation: %w", err)
	}
	return st.Incarnation, nil
}
