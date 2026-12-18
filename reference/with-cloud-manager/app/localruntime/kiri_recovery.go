package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type kiriRecovery struct {
	Engine, Profile, Config, Tag, ID, Link string
}

func (j kiriJob) recoveryPath() string {
	return filepath.Join(j.journal, "kiri-"+digest([]byte(j.Name))+".pending")
}
func (j kiriJob) recovery(tag string) kiriRecovery {
	raw, _ := json.Marshal(j.kiriProfile)
	return kiriRecovery{Engine: j.engine.EngineID, Profile: j.Name, Config: digest(raw), Tag: tag}
}

// 在产生副作用前落盘，更新时先同步临时文件，再原子替换。
func (j kiriJob) persist(r kiriRecovery) error {
	if j.journal == "" {
		return nil
	}
	f, err := os.CreateTemp(j.journal, ".kiri-")
	if err != nil {
		return errJournal
	}
	defer os.Remove(f.Name())
	if errors.Join(json.NewEncoder(f).Encode(r), f.Sync(), f.Close()) != nil || os.Rename(f.Name(), j.recoveryPath()) != nil {
		return errJournal
	}
	dir, err := os.Open(j.journal)
	if err != nil {
		return errJournal
	}
	return errors.Join(dir.Sync(), dir.Close())
}
func (j kiriJob) clearRecovery() error {
	if j.journal == "" {
		return nil
	}
	return os.Remove(j.recoveryPath())
}

func (cfg collectorConfig) recoverKiri(parent context.Context) error {
	if cfg.OperationJournal == "" {
		return nil
	}
	files, err := os.ReadDir(cfg.OperationJournal)
	if err != nil {
		return errJournal
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), "kiri-") || !strings.HasSuffix(f.Name(), ".pending") {
			continue
		}
		path := filepath.Join(cfg.OperationJournal, f.Name())
		data, err := privateFile(path, 4096)
		var r kiriRecovery
		if err != nil || json.Unmarshal(data, &r) != nil {
			return errJournal
		}
		j, closeClient, err := cfg.openKiri(r.Profile)
		if err != nil {
			return errJournal
		}
		ctx, cancel := context.WithTimeout(parent, time.Minute)
		ok := path == j.recoveryPath() && j.reclaim(ctx, r)
		cancel()
		closeClient()
		if !ok {
			return errJournal
		}
	}
	return nil
}

func (j kiriJob) reclaim(ctx context.Context, r kiriRecovery) bool {
	expected := j.recovery(r.Tag)
	if expected.Engine != r.Engine || expected.Config != r.Config || expected.Profile != r.Profile || !j.verify(ctx) {
		return false
	}
	if j.Action == "machine-lease" {
		node, err := j.instance(ctx)
		if err != nil {
			return false
		}
		if node.ID != "" {
			if !validSHA(r.ID) || node.ID != r.ID || j.docker(ctx, "rm", "-f", "-v", node.ID).Run() != nil {
				return false
			}
		}
	} else if j.Action == "preview" || j.Action == "share" {
		if !strings.HasPrefix(r.Tag, "cm-preview-") || !kiriFileName.MatchString(r.Tag) {
			return false
		}
		if j.Action == "share" {
			_, err := os.Lstat(j.LinkFile)
			if err == nil {
				data, readErr := privateFile(j.LinkFile, 4096)
				if readErr != nil || digest(data) != r.Link || os.Remove(j.LinkFile) != nil {
					return false
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return false
			}
		}
		var container kiriInstance
		err := dockerGet(ctx, j.client, "http://docker", "/containers/"+r.Tag+"/json", "", &container)
		if err == nil {
			if !validSHA(container.ID) || r.ID != "" && container.ID != r.ID || container.Config.Labels["dev.plumego.preview"] != r.Tag || j.docker(ctx, "rm", "-fv", container.ID).Run() != nil {
				return false
			}
		} else if !errors.Is(err, errDockerAbsent) {
			return false
		}
		var image struct {
			Config struct{ Labels map[string]string }
		}
		err = dockerGet(ctx, j.client, "http://docker", "/images/"+r.Tag+"/json", "", &image)
		if err == nil {
			if image.Config.Labels["dev.plumego.revision"] != j.Commit || !j.verify(ctx) || j.docker(ctx, "image", "rm", r.Tag).Run() != nil {
				return false
			}
		} else if !errors.Is(err, errDockerAbsent) {
			return false
		}
	} else {
		return false
	}
	return j.verify(ctx) && j.clearRecovery() == nil
}
