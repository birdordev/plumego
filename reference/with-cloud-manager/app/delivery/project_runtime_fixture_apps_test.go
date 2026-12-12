package delivery

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func buildRuntimeFixtureApp(t *testing.T, receipt ProjectRuntimeInstallReceipt, work, version string) string {
	t.Helper()
	switch receipt.Kind {
	case "python":
		return writeRuntimeAppFile(t, work, "server.py", strings.ReplaceAll(pythonRuntimeApp, "RELEASE_MARKER", version))
	case "php":
		return writeRuntimeAppFile(t, work, "server.php", strings.ReplaceAll(phpRuntimeApp, "RELEASE_MARKER", version))
	case "java":
		source := writeRuntimeAppFile(t, work, "App.java", strings.ReplaceAll(javaRuntimeApp, "RELEASE_MARKER", version))
		binaryDir := filepath.Dir(receipt.Binary)
		runRuntimeFixtureTool(t, work, filepath.Join(binaryDir, "javac"), source)
		app := filepath.Join(work, "app.jar")
		runRuntimeFixtureTool(t, work, filepath.Join(binaryDir, "jar"), "--create", "--file", app, "--main-class", "App", "App.class")
		return app
	case "dotnet":
		project := writeRuntimeAppFile(t, work, "App.csproj", dotnetRuntimeProject)
		config := writeRuntimeAppFile(t, work, "NuGet.Config", "<configuration><packageSources><clear /></packageSources></configuration>")
		writeRuntimeAppFile(t, work, "Program.cs", strings.ReplaceAll(dotnetRuntimeApp, "RELEASE_MARKER", version))
		output := filepath.Join(work, "out")
		runRuntimeFixtureTool(t, work, receipt.Binary, "build", project, "--configfile", config, "--output", output)
		return filepath.Join(output, "App.dll")
	default:
		t.Fatalf("no runtime fixture for %s", receipt.Kind)
		return ""
	}
}

func writeRuntimeAppFile(t *testing.T, dir, name, source string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runRuntimeFixtureTool(t *testing.T, work, binary string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/usr/sbin/runuser", append([]string{"-u", "daemon", "--", binary}, args...)...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "DOTNET_CLI_HOME="+work, "DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1",
		"XDG_DATA_HOME="+work, "XDG_RUNTIME_DIR="+filepath.Join(work, ".xdg-runtime"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", filepath.Base(binary), args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}

func makeRuntimeBuildDir(t *testing.T, work string) {
	t.Helper()
	makeRuntimeFixtureDir(t, work, 0755)
	setRuntimeFixtureOwner(t, work)
	state := filepath.Join(work, ".xdg-runtime")
	makeRuntimeFixtureDir(t, state, 0700)
	setRuntimeFixtureOwner(t, state)
}

func setRuntimeFixtureOwner(t *testing.T, path string) {
	t.Helper()
	account, err := user.Lookup("daemon")
	if err != nil {
		t.Fatal(err)
	}
	uid, uidErr := strconv.Atoi(account.Uid)
	gid, gidErr := strconv.Atoi(account.Gid)
	if err := errors.Join(uidErr, gidErr); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		t.Fatal(err)
	}
}

const pythonRuntimeApp = `from http.server import BaseHTTPRequestHandler, HTTPServer
import sys

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'RELEASE_MARKER')

HTTPServer(('127.0.0.1', int(sys.argv[1])), Handler).serve_forever()
`

const phpRuntimeApp = `<?php
$server = stream_socket_server('tcp://127.0.0.1:' . (int) $argv[1]);
while ($connection = stream_socket_accept($server, -1)) {
    while (($line = fgets($connection)) !== false && trim($line) !== '') {
    }
    $body = 'RELEASE_MARKER';
    fwrite($connection, "HTTP/1.1 200 OK\r\nContent-Length: " . strlen($body) . "\r\nConnection: close\r\n\r\n" . $body);
    fclose($connection);
}
`

const javaRuntimeApp = `import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;

public class App {
    public static void main(String[] args) throws Exception {
        var server = HttpServer.create(new InetSocketAddress("127.0.0.1", Integer.parseInt(args[0])), 0);
        byte[] body = "RELEASE_MARKER".getBytes(StandardCharsets.UTF_8);
        server.createContext("/readyz", request -> {
            request.sendResponseHeaders(200, body.length);
            try (var out = request.getResponseBody()) {
                out.write(body);
            }
        });
        server.start();
    }
}
`

const dotnetRuntimeProject = `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>net10.0</TargetFramework>
  </PropertyGroup>
</Project>
`

const dotnetRuntimeApp = `using System.Net;
using System.Text;
using System.Threading;

using var mutex = new Mutex(false, "PlumegoNativeRuntimeProbe");
using var server = new HttpListener();
server.Prefixes.Add("http://127.0.0.1:" + args[0] + "/");
server.Start();
var body = Encoding.UTF8.GetBytes("RELEASE_MARKER");
while (true) {
    var request = server.GetContext();
    request.Response.StatusCode = 200;
    request.Response.ContentLength64 = body.Length;
    request.Response.OutputStream.Write(body);
    request.Response.Close();
}
`
