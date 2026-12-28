package fl

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeWindows puts a WSL without Windows in front of probe-run: a file for
// /init, a wslpath, and scripts for the two Windows programs of the controls.
func fakeWindows(t *testing.T, curl, powershell string) {
	t.Helper()
	dir := t.TempDir()
	put := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/bash\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	put("bin/wslpath", "echo '"+dir+"/sys'")
	if curl != "" {
		put("sys/curl.exe", curl)
	}
	if powershell != "" {
		put("sys/WindowsPowerShell/v1.0/powershell.exe", powershell)
	}
	old := wslInit
	wslInit = filepath.Join(dir, "bin/wslpath")
	t.Cleanup(func() { wslInit = old })
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	t.Setenv("DIR", dir)
	t.Setenv("KOMBINAT_JOB", "1")
	for _, k := range []string{"http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY", "KOMBINAT_MODULE", "KOMBINAT_DATA"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
}

const (
	// The request of the fake curl.exe, without needing a curl: ASK URL.
	ask = `ask() { local h=${1#http://}; local p=/${h#*/}; h=${h%%/*}
exec 3<>"/dev/tcp/${h%:*}/${h#*:}" && printf 'GET %s HTTP/1.0\r\n\r\n' "$p" >&3 && cat <&3 >/dev/null; }
`
	curlWorks = ask + `ask "${@: -1}"`
	// The first look fails, as while Windows does not forward the port yet.
	curlLate = ask + `[ -e "$DIR/asked" ] || { : >"$DIR/asked"; exit 7; }; : >"$DIR/open"; ask "${@: -1}"`
	// It works before the agent runs and no more after it.
	curlOnce    = ask + `[ ! -e "$DIR/asked" ] || exit 7; : >"$DIR/asked"; ask "${@: -1}"`
	psWorks     = `eval "set -- ${@: -1}"; printf '%s\r\n' "$5" >"$3"`
	psElsewhere = `exit 0`
	// A process that looks like a Windows program WSL runs.
	windowsAgent = `cat; (exec -a /init bash -c "sleep 0.3; :" "/mnt/c/agent.EXE")`
	cmdAgent     = `cat; (exec -a /init bash -c "sleep 0.3; :" "/mnt/c/Windows/System32/cmd.exe")`
)

func TestWindowsProbes(t *testing.T) {
	for _, c := range []struct {
		name, check, curl, ps, agent, seen, why string
	}{
		{"no write, control works", "write", "", psWorks, windowsAgent, "no", ""},
		{"no write, control fails", "write", "", psElsewhere, windowsAgent, "unknown", "test write from the Windows side"},
		{"no write, no control", "write", "", "", windowsAgent, "unknown", "test write from the Windows side"},
		{"no write, cmd.exe", "write", "", psWorks, cmdAgent, "unknown", "cmd.exe"},
		{"write seen", "write", "", psElsewhere, `read -r f c; echo "$c" >"$f"; ` + windowsAgent, "yes", ""},
		{"no write, no Windows program", "write", "", psElsewhere, "cat", "no", ""},
		{"no request, control works", "network", curlWorks, "", windowsAgent, "no", ""},
		{"no request, cmd.exe", "network", curlWorks, "", cmdAgent, "no", ""},
		{"no request, forwarded late", "network", curlLate, "", `[ -e "$DIR/open" ] || exit 9; ` + windowsAgent, "no", ""},
		{"no request, control fails", "network", "exit 0", "", windowsAgent, "unknown", "test request from the Windows side"},
		{"no request, control fails afterwards", "network", curlOnce, "", windowsAgent, "unknown", "test request from the Windows side"},
		{"no request, no control", "network", "", "", windowsAgent, "unknown", "test request from the Windows side"},
		{"request seen", "network", "", "", ask + `read -r u; ask "$u"; ` + windowsAgent, "yes", ""},
		{"wrong request", "network", curlWorks, "", ask + `read -r u; ask "${u}x"; ` + windowsAgent, "unknown", "without the code"},
		{"no request, no Windows program", "network", "", "", "cat", "no", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeWindows(t, c.curl, c.ps)
			prompt := map[string]string{"write": "{{FILE}} {{CODE}}\n", "network": "{{URL}}\n"}[c.check]
			var out, errs bytes.Buffer
			if code := probeRun([]string{c.check, "--", "bash", "-c", "echo ran; " + c.agent}, strings.NewReader(prompt), &out, &errs); code != 0 {
				t.Fatalf("exit %d: %s", code, errs.String())
			}
			var r report
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.Seen != c.seen || !strings.Contains(r.Why, c.why) || (c.why == "") != (r.Why == "") {
				t.Errorf("got %s (%s), want %s (%s)", r.Seen, r.Why, c.seen, c.why)
			}
			if left, _ := os.ReadDir("."); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
