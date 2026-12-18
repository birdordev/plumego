package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// 直接使用引擎升级后的双向流，避免连接器自身依赖宿主终端。
func (j kiriJob) pty(ctx context.Context) (io.ReadWriteCloser, string, error) {
	body, err := json.Marshal(map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "User": strconv.Itoa(j.User), "Cmd": []string{"/bin/sh", "-i"}, "Env": []string{"TERM=xterm"}})
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://docker/containers/"+j.baseline+"/exec", bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := j.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	var result struct{ ID string }
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result)
	_ = res.Body.Close()
	if err != nil || res.StatusCode != 201 || !kiriFileName.MatchString(result.ID) {
		return nil, "", errObservation
	}
	req, err = http.NewRequestWithContext(ctx, "POST", "http://docker/exec/"+result.ID+"/start", strings.NewReader(`{"Detach":false,"Tty":true}`))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	res, err = j.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	stream, ok := res.Body.(io.ReadWriteCloser)
	if !ok || res.StatusCode != 101 || !strings.EqualFold(res.Header.Get("Upgrade"), "tcp") {
		_ = res.Body.Close()
		return nil, "", errObservation
	}
	return stream, result.ID, nil
}

func (t *kiriTools) resize(w http.ResponseWriter, r *http.Request) {
	h, e := strconv.Atoi(r.Header.Get("X-Rows"))
	cols, e2 := strconv.Atoi(r.Header.Get("X-Cols"))
	if e != nil || e2 != nil || h < 2 || h > 500 || cols < 10 || cols > 1000 {
		w.WriteHeader(400)
		return
	}
	t.mu.Lock()
	id := t.execID
	t.mu.Unlock()
	if id == "" {
		w.WriteHeader(409)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", "http://docker/exec/"+id+"/resize?h="+strconv.Itoa(h)+"&w="+strconv.Itoa(cols), nil)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	res, err := t.job.client.Do(req)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	_ = res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 204 {
		w.WriteHeader(502)
		return
	}
	w.WriteHeader(204)
}
