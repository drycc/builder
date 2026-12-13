package gitreceive

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/distribution/distribution/v3/registry/storage/driver/factory"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory"
	"github.com/drycc/builder/pkg/sys"
	"github.com/drycc/controller-sdk-go/api"
	"github.com/drycc/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
)

type testJSONStruct struct {
	Foo string `json:"foo,omitempty"`
}

func TestBuild(t *testing.T) {
	config := &Config{}
	env := sys.NewFakeEnv()
	// NOTE(bacongobbler): there's a little easter egg here... ;)
	sha := "0462cef5812ce31fe12f25596ff68dc614c708af"

	tmpDir, err := os.MkdirTemp("", "tmpdir")
	if err != nil {
		t.Fatalf("error creating temp directory (%s)", err)
	}

	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			t.Fatalf("failed to remove tmpdir (%s)", err)
		}
	}()

	config.GitHome = tmpDir

	storageDriver, err := factory.Create(context.Background(), "inmemory", nil)
	if err != nil {
		t.Fatal(err)
	}

	err = build(config, storageDriver, nil, env, "abc123")
	expected := "git sha abc123 was invalid"
	if err.Error() != expected {
		t.Errorf("expected '%s', got '%v'", expected, err.Error())
	}

	if err := build(config, storageDriver, nil, env, sha); err == nil {
		t.Error("expected running build() without valid controller client info to fail")
	}

	config.ControllerURL = "http://localhost:1234"

	if err := build(config, storageDriver, nil, env, sha); err == nil {
		t.Error("expected running build() without valid credentials to fail")
	}

	if err := build(config, storageDriver, nil, env, sha); err == nil {
		t.Error("expected running build() without a valid controller connection to fail")
	}
}

func TestRepoCmd(t *testing.T) {
	cmd := repoCmd("/tmp", "ls")
	if cmd.Dir != "/tmp" {
		t.Errorf("expected '%s', got '%s'", "/tmp", cmd.Dir)
	}
}

func TestGetProcfileFromRepoSuccess(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "tmpdir")
	if err != nil {
		t.Fatalf("error creating temp directory (%s)", err)
	}
	data := []byte("web: example-go")
	if err := os.WriteFile(tmpDir+"/Procfile", data, 0o644); err != nil {
		t.Fatalf("error creating %s/Procfile (%s)", tmpDir, err)
	}
	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			t.Fatalf("failed to remove Procfile from %s (%s)", tmpDir, err)
		}
	}()
	procType, err := getProcfile(tmpDir)
	actualData := api.ProcessType{}
	yaml.Unmarshal(data, &actualData)
	assert.Equal(t, err, nil)
	assert.Equal(t, procType, actualData, "data")
}

func TestGetProcfileFromRepoFailure(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "tmpdir")
	if err != nil {
		t.Fatalf("error creating temp directory (%s)", err)
	}
	data := []byte("web= example-go")
	if err := os.WriteFile(tmpDir+"/Procfile", data, 0o644); err != nil {
		t.Fatalf("error creating %s/Procfile (%s)", tmpDir, err)
	}
	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			t.Fatalf("failed to remove Procfile from %s (%s)", tmpDir, err)
		}
	}()
	_, err = getProcfile(tmpDir)

	assert.True(t, err != nil, "no error received when there should have been")
}

func TestGetProcfileFromServerSuccess(t *testing.T) {
	data := []byte("")
	expect, _ := getProcfile("")
	actualData := api.ProcessType{}
	yaml.Unmarshal(data, &actualData)
	assert.Equal(t, expect, actualData)
}

func TestPrettyPrintJSON(t *testing.T) {
	f := testJSONStruct{Foo: "bar"}
	output, err := prettyPrintJSON(f)
	if err != nil {
		t.Errorf("expected error to be nil, got '%v'", err)
	}
	expected := `{
  "foo": "bar"
}
`
	if output != expected {
		t.Errorf("expected\n%s, got\n%s", expected, output)
	}
	output, err = prettyPrintJSON(testJSONStruct{})
	if err != nil {
		t.Errorf("expected error to be nil, got %v", err)
	}
	expected = "{}\n"
	if output != expected {
		t.Errorf("expected\n%s, got\n%s", expected, output)
	}
}

func TestPrettyPrintJSONRedactsImagebuilderJobEnvironment(t *testing.T) {
	job, err := newImagebuilderJob(templateForConstruction(t), constructionInput())
	require.NoError(t, err)
	_, gateway, build := jobRoles(t, job)
	gatewayPassword := requireEnv(t, gateway, "GATEWAY_PASS").Value
	originalGatewayPassword := gatewayPassword

	output, err := prettyPrintJSON(job)
	require.NoError(t, err)
	for _, value := range []string{
		gatewayPassword,
		requireEnv(t, gateway, "GATEWAY_USER").Value,
		"global-value",
		"home/test/tar",
		"long-lived-storage-secret",
		"long-lived-registry-password",
		"application-registry-secret",
	} {
		assert.NotContains(t, output, value)
	}
	assert.Contains(t, output, `"value": "[REDACTED]"`)
	assert.Contains(t, output, `"name": "registry-secret"`)
	assert.Equal(t, originalGatewayPassword, requireEnv(t, gateway, "GATEWAY_PASS").Value,
		"debug rendering must not mutate the Job sent to Kubernetes")
	assert.Equal(t, "global-value", requireEnv(t, build, "GLOBAL_KEY").Value)
}

func TestCheckImagebuilderPodStatusDiagnosesGatewayStartup(t *testing.T) {
	started := false
	cases := map[string]struct {
		gateway       corev1.ContainerStatus
		errorContains []string
	}{
		"waiting after a crash": {
			gateway: corev1.ContainerStatus{
				Name: gatewayContainerName,
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
					Reason:  "CrashLoopBackOff",
					Message: "back-off restarting failed container",
				}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 29,
					Reason:   "Error",
				}},
			},
			errorContains: []string{"drycc-imagebuilder-registry exited with code 29", "CrashLoopBackOff"},
		},
		"running with a failed startup probe": {
			gateway: corev1.ContainerStatus{
				Name:    gatewayContainerName,
				State:   corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				Started: &started,
			},
			errorContains: []string{"drycc-imagebuilder-registry startup probe has not succeeded"},
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			pod := &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				InitContainerStatuses: []corev1.ContainerStatus{
					terminatedContainerStatus(sourceContainerName, 0),
					test.gateway,
				},
			}}
			err := checkImagebuilderPodStatus(pod)
			require.Error(t, err)
			for _, expected := range test.errorContains {
				assert.Contains(t, err.Error(), expected)
			}
		})
	}
}

func TestImagebuilderPodLogOptionsSelectMainContainer(t *testing.T) {
	options := imagebuilderPodLogOptions()
	assert.Equal(t, "drycc-imagebuilder", options.Container)
	assert.True(t, options.Follow)
}

func captureOutput(f func()) string {
	var buf bytes.Buffer
	log.DefaultLogger.SetDebug(true)
	log.DefaultLogger.SetStdout(&buf)
	f()
	return buf.String()
}

func TestRunCmd(t *testing.T) {
	cmd := exec.Command("ls")
	if err := run(cmd); err != nil {
		t.Errorf("expected error to be nil, got %v", err)
	}

	// test log output
	output := captureOutput(func() {
		run(cmd)
	})
	expected := "running [ls]\n"
	if output != expected {
		t.Errorf("expected '%s', got '%s'", expected, output)
	}
	cmd.Dir = "/"
	expected = "running [ls] in directory /\n"
	output = captureOutput(func() {
		run(cmd)
	})
	if output != expected {
		t.Errorf("expected '%s', got '%s'", expected, output)
	}
}
