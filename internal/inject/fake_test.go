package inject

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// The tests run a real program in place of kubectl: this test binary itself,
// under the name kubectl. It keeps a made-up cluster in a file. So the tests
// cover how we start, stop and read kubectl too.

// fakeCluster is that file. Tests set the fields to make kubectl misbehave.
type fakeCluster struct {
	Service     string   // the only one in the shop; kubectl refuses to touch another
	Image       string   // what it runs; "" if it is not there
	OnNodes     []string // the images that can start
	Unhealthy   bool     // it has a pod that is not available
	NoSnow      bool     // the namespace nidana does not exist
	OldSnow     bool     // fakesnow does not mount the ConfigMap
	Record      string   // what is in the ConfigMap; "" if there is none
	Served      string   // what fakesnow has seen of it
	ServedAfter int      // how many times fakesnow still answers as before

	Fail    string // commands that contain this fail
	Hang    string // commands that contain this never return
	KillAt  int    // kill the injector during this call, counted from 1
	KillPre bool   // before the call does its work, not after

	Calls []string // every command, with what it got on stdin
}

const (
	oldImage   = "registry.example/shop/checkout:1d8d000"
	otherImage = "registry.example/shop/checkout:abcdef0"
	fakeConfig = "/made/up/nidana.conf"
	seededHigh = 30016 // the highest number fakesnow starts with
)

// TestMain runs the tests, or one of the two other programs this binary can be:
// kubectl, and an injector that a test can kill.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "kubectl" {
		if err := fakeKubectl(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if dir := os.Getenv("INJECT_TEST_PLANT"); dir != "" {
		if err := testInjector(dir, os.Stdout).Plant(context.Background(), os.Getenv("INJECT_TEST_FAULT")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// With -race, every program sleeps for a second before it exits. For the
	// stand-ins, which run hundreds of times, turn that off. This process has
	// read the setting already, so nothing changes for the tests themselves.
	if err := os.Setenv("GORACE", "atexit_sleep_ms=0"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// fakeKubectl does what kubectl would do, for the commands we use only. Any
// other command is an error.
func fakeKubectl(args []string) error {
	file := filepath.Join(filepath.Dir(os.Args[0]), "cluster.json")
	c, err := readCluster(file)
	if err != nil {
		return err
	}
	if len(args) < 2 || args[0] != "--kubeconfig" || args[1] != fakeConfig {
		return fmt.Errorf("the kubeconfig file is not named: %q", args)
	}
	command := strings.Join(args[2:], " ")
	var stdin []byte
	if strings.HasSuffix(command, "-f -") {
		if stdin, err = io.ReadAll(os.Stdin); err != nil {
			return err
		}
	}
	c.Calls = append(c.Calls, strings.TrimSpace(command+" "+string(stdin)))
	call := len(c.Calls)

	kill := func() { _ = syscall.Kill(os.Getppid(), syscall.SIGKILL) }
	if call == c.KillAt && c.KillPre {
		// Write first: the test reads the file as soon as the injector is dead.
		if err := writeCluster(file, c); err != nil {
			return err
		}
		kill()
		return nil
	}
	out, workErr := "", error(nil)
	switch {
	case c.Hang != "" && strings.Contains(command, c.Hang):
		if err := writeCluster(file, c); err != nil {
			return err
		}
		time.Sleep(time.Hour)
	case c.Fail != "" && strings.Contains(command, c.Fail):
		workErr = errors.New("Unable to connect to the server: made up")
	default:
		out, workErr = c.do(command, stdin)
	}
	if err := writeCluster(file, c); err != nil {
		return err
	}
	if call == c.KillAt {
		kill()
	}
	fmt.Print(out)
	return workErr
}

// do carries out one command and returns what kubectl prints.
func (c *fakeCluster) do(command string, stdin []byte) (string, error) {
	const snowProxy = "get --raw /api/v1/namespaces/nidana/services/fakesnow:http/proxy/api/now/table/change_request?sysparm_fields=number,u_git_commit"
	image, isSetImage := strings.CutPrefix(command, "-n shop set image deployment/"+c.Service+" "+c.Service+"=")
	switch {
	case command == "-n shop get deployment "+c.Service+" --ignore-not-found -o json":
		if c.Image == "" {
			return "", nil
		}
		available := 1
		if c.Unhealthy || !slices.Contains(c.OnNodes, c.Image) {
			available = 0
		}
		return fmt.Sprintf(`{"metadata":{"generation":3},
			"spec":{"replicas":1,"template":{"spec":{"containers":[{"name":%q,"image":%q}]}}},
			"status":{"observedGeneration":3,"replicas":1,"updatedReplicas":1,"availableReplicas":%d}}`, c.Service, c.Image, available), nil

	case isSetImage:
		if c.Image == "" {
			return "", errors.New("Error from server (NotFound): deployment not found")
		}
		c.Image = image
		return "deployment.apps/" + c.Service + " image updated\n", nil

	case strings.HasPrefix(command, "-n shop rollout status deployment/"+c.Service+" --timeout="):
		if !slices.Contains(c.OnNodes, c.Image) {
			return "", errors.New("error: timed out waiting for the condition")
		}
		return "successfully rolled out\n", nil

	case command == "-n nidana get deployment fakesnow --ignore-not-found -o json":
		if c.NoSnow {
			return "", nil
		}
		volumes := `[{"name":"changes","configMap":{"name":"fakesnow-changes","optional":true}}]`
		if c.OldSnow {
			volumes = "[]"
		}
		return `{"spec":{"replicas":1,"template":{"spec":{"volumes":` + volumes + `}}}}`, nil

	case command == "-n nidana get configmap fakesnow-changes --ignore-not-found -o name":
		if c.Record == "" {
			return "", nil
		}
		return "configmap/fakesnow-changes\n", nil

	case command == "-n nidana create -f -":
		var m struct {
			Kind     string            `json:"kind"`
			Metadata map[string]string `json:"metadata"`
			Data     map[string]string `json:"data"`
		}
		if err := json.Unmarshal(stdin, &m); err != nil {
			return "", err
		}
		if m.Kind != "ConfigMap" || m.Metadata["name"] != "fakesnow-changes" || c.Record != "" || c.NoSnow {
			return "", fmt.Errorf("cannot create %s", stdin)
		}
		c.Record = m.Data["changes.json"]
		return "", nil

	case command == "-n nidana delete configmap fakesnow-changes --ignore-not-found":
		if c.NoSnow {
			return "", errors.New(`Error from server (NotFound): namespaces "nidana" not found`)
		}
		c.Record = ""
		return "", nil

	case command == snowProxy:
		if c.NoSnow {
			return "", errors.New(`Error from server (NotFound): services "fakesnow" not found`)
		}
		if c.Served != c.Record {
			if c.ServedAfter > 0 {
				c.ServedAfter--
			} else {
				c.Served = c.Record
			}
		}
		result := []map[string]string{{"number": "CHG0030001", "u_git_commit": "x"}, {"number": fmt.Sprintf("CHG%07d", seededHigh), "u_git_commit": "y"}}
		if c.Served != "" {
			var extra []incident.Change
			if err := json.Unmarshal([]byte(c.Served), &extra); err != nil {
				return "", err
			}
			for _, e := range extra {
				result = append(result, map[string]string{"number": e.ID, "u_git_commit": e.Commit})
			}
		}
		raw, err := json.Marshal(map[string]any{"result": result})
		return string(raw), err
	}
	return "", fmt.Errorf("the stand-in for kubectl does not know: %s", command)
}

func readCluster(file string) (*fakeCluster, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var c fakeCluster
	return &c, json.Unmarshal(raw, &c)
}

// writeCluster replaces the file in one step. The injector kills a kubectl that takes
// too long, and a file that was only half written would break the test.
func writeCluster(file string, c *fakeCluster) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.WriteFile(file+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}
