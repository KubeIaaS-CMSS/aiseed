package selfinstall

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ErrClusterMember reports a single-server command run on a directory that
// still carries the markers of a retired control-plane cluster installation.
// The cluster runtime is no longer built, but such directories can survive an
// upgrade, and a single-server command must not act on one blindly.
var ErrClusterMember = errors.New("this installation is a control-plane cluster member")

// ClusterMember reports whether dataDir still carries a cluster installation's
// markers: enrollment configuration, an unfinished join, or a database with a
// second member. It reads marker files only, so it also recognizes a directory
// left by a build that had the cluster runtime.
func ClusterMember(dataDir string) (bool, error) {
	if dataDir == "" {
		return false, nil
	}
	if _, err := os.Lstat(filepath.Join(dataDir, "cluster-enrollment", "config.json")); err == nil {
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	single, err := ordinarySingleMemberDatabase(filepath.Join(dataDir, "aiseed.db"))
	if err != nil {
		return false, err
	}
	return !single, nil
}

// ordinarySingleMemberDatabase is true when the directory has no unfinished
// join and no second Raft member. It reads marker files only and does not
// migrate the database to answer; the markers left by a previous clustered
// install are the evidence that a directory is not an ordinary install.
func ordinarySingleMemberDatabase(dbPath string) (bool, error) {
	if _, err := os.Lstat(dbPath + ".join"); err == nil {
		return false, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	metadata := filepath.Join(dbPath+".dqlite", "cluster.yaml")
	info, err := os.Lstat(metadata)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<10 {
		return false, errors.New("native membership file must be regular and bounded")
	}
	raw, err := os.ReadFile(metadata)
	if err != nil {
		return false, err
	}
	var members []struct {
		ID      uint64 `yaml:"ID"`
		Address string `yaml:"Address"`
	}
	if err := yaml.Unmarshal(raw, &members); err != nil {
		return false, fmt.Errorf("read native membership: %w", err)
	}
	return len(members) <= 1, nil
}

// refuseClusterMember stops a single-server command before it changes
// anything when the directory still carries cluster-installation markers.
// Those directories were run by the cluster's own service unit alongside a
// database process; this build has no cluster runtime and must not act on
// them as if they were ordinary installs.
func (i *Installer) refuseClusterMember(command string) error {
	member, err := ClusterMember(i.layout.DataDir)
	if err != nil {
		return fmt.Errorf("cannot tell whether %s is a former cluster installation: %w", i.layout.Dir, err)
	}
	if !member {
		return nil
	}
	return fmt.Errorf("%w (%s): `aiseed %s` acts on one server only; this directory still carries the markers of a control-plane cluster installation and this build has no cluster runtime; nothing was changed. Move the directory aside or clean up its markers before using it as a single server",
		ErrClusterMember, i.layout.DataDir, command)
}
