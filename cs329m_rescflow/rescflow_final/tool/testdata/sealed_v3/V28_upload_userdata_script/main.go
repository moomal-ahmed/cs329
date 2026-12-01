// Adapted from wgpsec/redc app_ssh.go (App.UploadUserdataScript). The project, case,
// deployment service, sshutil client/session and i18n helpers are in-file stand-ins;
// the session records the command and stdin instead of contacting a server.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var mode string

// i18n stand-ins.
func T(key string) string                      { return key }
func Tf(key string, args ...interface{}) string { return key + ": " + fmt.Sprint(args...) }

type SSHConfig struct {
	Host string
	User string
}

type Case struct {
	ID   string
	Host string
}

func (c *Case) GetSSHConfig() (*SSHConfig, error) {
	if c.Host == "" {
		return nil, errors.New("case has no public ip")
	}
	return &SSHConfig{Host: c.Host, User: "root"}, nil
}

type Project struct {
	cases map[string]*Case
}

func (p *Project) GetCase(id string) (*Case, error) {
	c, ok := p.cases[id]
	if !ok {
		return nil, fmt.Errorf("case %s not found", id)
	}
	return c, nil
}

type CustomDeploymentService struct {
	hosts map[string]string
}

// sshutil stand-ins.
type Client struct{ cfg *SSHConfig }

func NewClient(cfg *SSHConfig) (*Client, error) {
	if strings.HasPrefix(cfg.Host, "unreachable") {
		fmt.Println("ssh connect", cfg.Host, false)
		return nil, errors.New("dial tcp: i/o timeout")
	}
	fmt.Println("ssh connect", cfg.Host, true)
	return &Client{cfg: cfg}, nil
}

func (c *Client) NewSession() (*Session, error) {
	if mode == "sessfail" {
		fmt.Println("ssh session", false)
		return nil, errors.New("administratively prohibited")
	}
	fmt.Println("ssh session", true)
	return &Session{}, nil
}

func (c *Client) Close() error {
	fmt.Println("ssh client closed")
	return nil
}

type Session struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

func (s *Session) Run(cmd string) error {
	data, _ := io.ReadAll(s.Stdin)
	fmt.Printf("ssh run %q stdin=%d bytes\n", cmd, len(data))
	if mode == "runfail" {
		fmt.Fprint(s.Stderr, "cat: /tmp: Permission denied")
		return errors.New("Process exited with status 1")
	}
	return nil
}

func (s *Session) Close() error {
	fmt.Println("ssh session closed")
	return nil
}

type FileTransferResult struct {
	Success bool
	Error   string
}

type App struct {
	mu                      sync.Mutex
	project                 *Project
	customDeploymentService *CustomDeploymentService
}

func (a *App) getDeploymentSSHConfig(caseID string) (*SSHConfig, error) {
	a.mu.Lock()
	service := a.customDeploymentService
	a.mu.Unlock()
	host, ok := service.hosts[caseID]
	if !ok {
		return nil, fmt.Errorf("deployment %s not found", caseID)
	}
	return &SSHConfig{Host: host, User: "ubuntu"}, nil
}

// UploadUserdataScript 上传 userdata 脚本内容到远程服务器
func (a *App) UploadUserdataScript(caseID string, scriptContent string, fileName string) FileTransferResult {
	a.mu.Lock()
	project := a.project
	service := a.customDeploymentService
	a.mu.Unlock()

	result := FileTransferResult{}

	if project == nil {
		result.Error = T("app_project_not_loaded")
		return result
	}

	var sshConfig *SSHConfig

	c, caseErr := project.GetCase(caseID)
	if caseErr == nil {
		var err error
		sshConfig, err = c.GetSSHConfig()
		if err != nil {
			result.Error = Tf("app_ssh_config_failed", err)
			return result
		}
	} else {
		if service != nil {
			var err error
			sshConfig, err = a.getDeploymentSSHConfig(caseID)
			if err != nil {
				result.Error = Tf("app_case_or_deploy_not_found", caseID)
				return result
			}
		} else {
			result.Error = Tf("app_case_not_found", caseErr)
			return result
		}
	}

	client, err := NewClient(sshConfig)
	if err != nil {
		result.Error = Tf("app_ssh_connect_failed", err)
		return result
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		result.Error = Tf("app_ssh_session_failed", err)
		return result
	}
	defer session.Close()

	session.Stdin = strings.NewReader(scriptContent)

	safeFileName := filepath.Base(fileName)
	safeFileName = regexp.MustCompile(`[^a-zA-Z0-9._\-]`).ReplaceAllString(safeFileName, "_")
	remotePath := fmt.Sprintf("/tmp/%s", safeFileName)
	command := fmt.Sprintf("cat > %s && chmod +x %s", remotePath, remotePath)

	var stdoutBuf, stderrBuf strings.Builder
	session.Stdout = &stdoutBuf
	session.Stderr = &stderrBuf

	err = session.Run(command)

	if err != nil {
		result.Error = Tf("app_ssh_upload_failed", err, " ", stderrBuf.String())
		return result
	}

	result.Success = true
	return result
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	script, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("input missing")
		return
	}
	a := &App{
		project: &Project{cases: map[string]*Case{
			"case-1":  {ID: "case-1", Host: "10.0.0.5"},
			"case-np": {ID: "case-np"},
			"case-un": {ID: "case-un", Host: "unreachable.example"},
		}},
	}
	caseID := "case-1"
	switch mode {
	case "noproject":
		a.project = nil
	case "noip":
		caseID = "case-np"
	case "nocase":
		caseID = "case-404"
	case "deploy":
		caseID = "dep-7"
		a.customDeploymentService = &CustomDeploymentService{hosts: map[string]string{"dep-7": "172.16.0.9"}}
	case "nodeploy":
		caseID = "dep-8"
		a.customDeploymentService = &CustomDeploymentService{hosts: map[string]string{"dep-7": "172.16.0.9"}}
	case "connfail":
		caseID = "case-un"
	}
	// Concurrent readers of the app state while the upload runs.
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.mu.Lock()
			_ = a.project
			a.mu.Unlock()
		}()
	}
	res := a.UploadUserdataScript(caseID, string(script), "../init script (v2).sh")
	wg.Wait()
	fmt.Println("success", res.Success)
	fmt.Println("error", res.Error)
	fmt.Println("returned")
}
