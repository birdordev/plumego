package localruntime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// 构建上下文只来自审核过的本地提交，排除工作区和 .git 中的凭据。
func (j kiriJob) build(ctx context.Context, tag string) error {
	git := j.command(ctx, j.Git, "-C", j.Repository, "archive", "--format=tar", j.Commit)
	git.Env = append(git.Env, "GIT_NO_REPLACE_OBJECTS=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	archive, err := git.StdoutPipe()
	if err != nil {
		return err
	}
	if err = git.Start(); err != nil {
		return err
	}
	raw, readErr := io.ReadAll(io.LimitReader(archive, 64<<20+1))
	_ = archive.Close()
	if git.Wait() != nil || readErr != nil || len(raw) > 64<<20 || len(raw) == 0 {
		return ErrConflict
	}
	if !j.verify(ctx) {
		return ErrConflict
	}
	cmd := j.docker(ctx, "build", "--network=none", "--label", "dev.plumego.revision="+j.Commit, "-t", tag, "-")
	cmd.Env = append(cmd.Env, "DOCKER_BUILDKIT=0")
	cmd.Stdin = bytes.NewReader(raw)
	return cmd.Run()
}

func (j kiriJob) previewEndpoint(ctx context.Context, id, tag string) (*url.URL, error) {
	var v struct {
		ID              string
		Config          struct{ Labels map[string]string }
		State           struct{ Running bool }
		NetworkSettings struct {
			Ports map[string][]struct{ HostIP, HostPort string }
		}
	}
	if !validSHA(id) || dockerGet(ctx, j.client, "http://docker", "/containers/"+id+"/json", "", &v) != nil || v.ID != id || !v.State.Running || v.Config.Labels["dev.plumego.preview"] != tag {
		return nil, ErrConflict
	}
	ports := v.NetworkSettings.Ports[strconv.Itoa(j.AppPort)+"/tcp"]
	if len(ports) != 1 || ports[0].HostIP != "127.0.0.1" {
		return nil, ErrConflict
	}
	n, err := strconv.Atoi(ports[0].HostPort)
	if err != nil || n < 1024 || n > 65535 {
		return nil, ErrConflict
	}
	return &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(n)}, nil
}

func (j kiriJob) preview(parent context.Context, op Operation) (state string, sent bool) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(j.Port))
	if err != nil {
		return "", false
	}
	defer listener.Close()
	var key [32]byte
	if j.Action == "share" {
		key, err = kiriKey(j.PasswordFile)
		if _, check := os.Lstat(j.LinkFile); err != nil || !errors.Is(check, os.ErrNotExist) {
			return "", false
		}
	}
	tag := "cm-preview-" + digest([]byte(op.ID + op.Plan.SHA256))[:12] + "-" + strings.ToLower(rand.Text())
	j.pending = j.recovery(tag)
	if j.persist(j.pending) != nil {
		return "", false
	}
	if j.build(ctx, tag) != nil {
		return "", true
	}
	var id string
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
		defer stop()
		if !j.verify(cleanup) {
			state = ""
			return
		}
		if validSHA(id) && j.docker(cleanup, "rm", "-f", "-v", id).Run() != nil {
			state = ""
		}
		if j.docker(cleanup, "image", "rm", tag).Run() != nil || state == "closed" && j.clearRecovery() != nil {
			state = ""
		}
	}()
	if !j.verify(ctx) {
		return "", true
	}
	raw, err := j.docker(ctx, "run", "--detach", "--pull=never", "--name", tag, "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--memory=256m", "--cpus=1", "--pids-limit=128", "--user=65532:65532", "--label", "dev.plumego.preview="+tag,
		"-p", "127.0.0.1::"+strconv.Itoa(j.AppPort), tag).Output()
	id = strings.TrimSpace(string(raw))
	if err != nil || !validSHA(id) {
		return "", true
	}
	j.pending.ID = id
	if j.persist(j.pending) != nil {
		return "", true
	}
	endpoint, err := j.previewEndpoint(ctx, id, tag)
	// 冷启动时端口映射可能稍后可见，只重读，绝不重复创建。
	for attempts := 0; err != nil && attempts < 15 && j.verify(ctx); attempts++ {
		select {
		case <-ctx.Done():
			return "", true
		case <-time.After(200 * time.Millisecond):
		}
		endpoint, err = j.previewEndpoint(ctx, id, tag)
	}
	if err != nil {
		return "", true
	}
	if !previewReady(ctx, endpoint) {
		return "", true
	}
	session, stop := context.WithTimeout(parent, time.Duration(j.Seconds)*time.Second)
	defer stop()
	if !j.runPreview(session, listener, endpoint, key, id, tag) {
		return "", true
	}
	return "closed", true
}

func previewReady(ctx context.Context, endpoint *url.URL) bool {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 15 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return false
		}
		res, err := client.Do(req)
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode >= 200 && res.StatusCode < 400 {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return false
}

func (j kiriJob) runPreview(ctx context.Context, listener net.Listener, endpoint *url.URL, key [32]byte, id, tag string) bool {
	transport := &http.Transport{ResponseHeaderTimeout: 8 * time.Second, DisableKeepAlives: true}
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(endpoint)
		r.Out.Header.Del("Authorization")
		r.Out.Header.Del("Cookie")
	}, ModifyResponse: func(res *http.Response) error {
		res.Header.Del("Set-Cookie")
		res.Header.Set("Cache-Control", "no-store")
		return nil
	}}
	var requests atomic.Int64
	slots := make(chan struct{}, 8)
	session, stop := context.WithCancel(ctx)
	defer stop()
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > 3000 {
			w.WriteHeader(429)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Upgrade") != "" || r.ContentLength != 0 {
			w.WriteHeader(405)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(429)
			return
		}
		if j.Action == "share" {
			user, password, ok := r.BasicAuth()
			sum := sha256.Sum256([]byte(password))
			if !ok || user != "preview" || subtle.ConstantTimeCompare(sum[:], key[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="preview"`)
				w.WriteHeader(401)
				return
			}
			current, err := kiriKey(j.PasswordFile)
			if err != nil || subtle.ConstantTimeCompare(current[:], key[:]) != 1 {
				w.WriteHeader(403)
				stop()
				return
			}
		} else if r.Host != listener.Addr().String() {
			w.WriteHeader(403)
			return
		}
		observed, err := j.previewEndpoint(r.Context(), id, tag)
		if err != nil || observed.Host != endpoint.Host || !j.verify(r.Context()) {
			w.WriteHeader(503)
			stop()
			return
		}
		proxy.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: serve, ReadTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 16384, BaseContext: func(net.Listener) context.Context { return session }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener); stop() }()
	var success bool
	if j.Action == "share" {
		success = j.share(session)
	} else {
		<-session.Done()
		success = ctx.Err() != nil
	}
	err := srv.Close()
	return errors.Is(<-done, http.ErrServerClosed) && err == nil && success
}

// 公网地址只交付给站点私有文件；认证在本地代理完成，避免口令进入子进程参数。
func (j kiriJob) share(parent context.Context) bool {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// 父进程被强杀时，管道写端由内核关闭。监护进程随即终止隧道。
	const supervise = `"$@" </dev/null &
pid=$!
exec 1>&-
read -r ignored
kill -KILL "$pid" 2>/dev/null
wait "$pid" 2>/dev/null`
	cmd := j.command(context.WithoutCancel(ctx), "/bin/sh", "-c", supervise, "kiri-watch", j.Binary, "share", strconv.Itoa(j.Port), "--no-reserve", "--json")
	life, err := cmd.StdinPipe()
	if err != nil {
		return false
	}
	defer life.Close()
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	stop := context.AfterFunc(ctx, func() { _ = life.Close() })
	defer func() { stop(); _ = life.Close(); _ = cmd.Wait() }()
	scanner := bufio.NewScanner(pipe)
	var owned os.FileInfo
	defer func() {
		if f, err := os.Lstat(j.LinkFile); err == nil && owned != nil && os.SameFile(f, owned) {
			_ = os.Remove(j.LinkFile)
		}
	}()
	for scanner.Scan() {
		var event struct{ Event, URL string }
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.Event != "live" {
			continue
		}
		u, err := url.Parse(event.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || !strings.HasSuffix(u.Host, ".runkiri.cloud") || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
			return false
		}
		if owned != nil {
			return false
		}
		j.pending.Link = digest([]byte(u.String() + "\n"))
		if j.persist(j.pending) != nil {
			return false
		}
		f, err := os.OpenFile(j.LinkFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return false
		}
		owned, err = f.Stat()
		_, writeErr := io.WriteString(f, u.String()+"\n")
		if errors.Join(err, writeErr, f.Close()) != nil {
			return false
		}
	}
	return owned != nil && parent.Err() != nil
}
