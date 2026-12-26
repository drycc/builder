// Package gitreceive provides functionality for handling git receive operations.
package gitreceive

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/drycc/builder/pkg/controller"
	"github.com/drycc/builder/pkg/git"
	"github.com/drycc/builder/pkg/k8s"
	"github.com/drycc/builder/pkg/sys"
	drycc "github.com/drycc/controller-sdk-go"
	dryccAPI "github.com/drycc/controller-sdk-go/api"
	"github.com/drycc/controller-sdk-go/hooks"
	"github.com/drycc/pkg/log"
	"gopkg.in/yaml.v3"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/cache"
)

const (
	// TarKeyPattern is the template for storing tar key files.
	TarKeyPattern = "%s/tar"
	// GitKeyPattern is the template for storing git key files.
	GitKeyPattern = "home/%s:git-%s"
)

// repoCmd returns exec.Command(first, others...) with its current working directory repoDir
func repoCmd(repoDir, first string, others ...string) *exec.Cmd {
	cmd := exec.Command(first, others...)
	cmd.Dir = repoDir
	return cmd
}

// run prints the command it will execute to the debug log, then runs it and returns the result
// of run
func run(cmd *exec.Cmd) error {
	cmdStr := strings.Join(cmd.Args, " ")
	if cmd.Dir != "" {
		log.Debug("running [%s] in directory %s", cmdStr, cmd.Dir)
	} else {
		log.Debug("running [%s]", cmdStr)
	}
	return cmd.Run()
}

func build(
	conf *Config,
	storageDriver storagedriver.StorageDriver,
	// kubeClient *client.Client,
	kubeClient *kubernetes.Clientset,
	env sys.Env,
	rawGitSha string,
) error {
	// Rewrite regular expression, compatible with slug type
	storagedriver.PathRegexp = regexp.MustCompile(`^([A-Za-z0-9._:-]*(/[A-Za-z0-9._:-]+)*)+$`)

	repo := conf.Repository
	gitSha, err := git.NewSha(rawGitSha)
	if err != nil {
		return err
	}

	appName := conf.App()

	repoDir := filepath.Join(conf.GitHome, repo)
	buildDir := filepath.Join(repoDir, "build")

	if err := os.MkdirAll(buildDir, 0o700); err != nil {
		return fmt.Errorf("making the build directory %s (%s)", buildDir, err)
	}

	tmpDir, err := os.MkdirTemp(buildDir, "tmp")
	if err != nil {
		return fmt.Errorf("unable to create tmpdir %s (%s)", buildDir, err)
	}
	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			log.Info("unable to remove tmpdir %s (%s)", tmpDir, err)
		}
	}()

	client, err := controller.New(context.Background(), conf.ControllerURL)
	if err != nil {
		return err
	}

	// Get the application config from the controller, so we can check for a custom buildpack URL
	appConf, err := hooks.GetAppConfig(client, conf.Username, appName)
	if controller.CheckAPICompat(client, err) != nil {
		return err
	}

	// build a tarball from the new objects
	appTgz := fmt.Sprintf("%s.tar.gz", appName)
	gitArchiveCmd := repoCmd(repoDir, "git", "archive", "--format=tar.gz", fmt.Sprintf("--output=%s", appTgz), gitSha.Short())
	gitArchiveCmd.Stdout = os.Stdout
	gitArchiveCmd.Stderr = os.Stderr
	if err := run(gitArchiveCmd); err != nil {
		return fmt.Errorf("running %s (%s)", strings.Join(gitArchiveCmd.Args, " "), err)
	}
	absAppTgz := fmt.Sprintf("%s/%s", repoDir, appTgz)

	// untar the archive into the temp dir
	tarCmd := repoCmd(repoDir, "tar", "-xzf", appTgz, "-C", fmt.Sprintf("%s/", tmpDir))
	tarCmd.Stdout = os.Stdout
	tarCmd.Stderr = os.Stderr
	if err := run(tarCmd); err != nil {
		return fmt.Errorf("running %s (%s)", strings.Join(tarCmd.Args, " "), err)
	}

	stack := getStack(tmpDir, appConf)

	appTgzdata, err := os.ReadFile(absAppTgz)
	if err != nil {
		return fmt.Errorf("error while reading file %s: (%s)", appTgz, err)
	}

	tarKey := fmt.Sprintf(TarKeyPattern, fmt.Sprintf(GitKeyPattern, appName, gitSha.Short()))
	log.Debug("Uploading tar to %s", tarKey)

	if err := storageDriver.PutContent(context.Background(), tarKey, appTgzdata); err != nil {
		return fmt.Errorf("uploading %s to %s (%v)", absAppTgz, tarKey, err)
	}

	imageName := fmt.Sprintf("%s:git-%s", appName, gitSha.Short())
	buildJobName := imagebuilderJobName(appName, gitSha.Short())

	builderImageEnv, err := getImagebuilderEnv(&imageName, conf, env)
	if err != nil {
		return fmt.Errorf("error getting private registry details %s", err)
	}
	builderImageEnv["DRYCC_STACK"] = stack["name"]

	jobTemplate, err := loadImagebuilderJobTemplate("/etc/builder/job.yaml")
	if err != nil {
		return err
	}
	job, err := newImagebuilderJob(jobTemplate, imagebuilderJobInput{
		Name:         buildJobName,
		Namespace:    conf.PodNamespace,
		Image:        stack["image"],
		TarKey:       tarKey,
		GitShortHash: gitSha.Short(),
		OutputImage:  imageName,
		BuilderEnv:   builderImageEnv,
		AppValues:    appConf.Values,
		Debug:        conf.Debug,
	})
	if err != nil {
		return err
	}
	jobWaitDuration := imagebuilderJobWaitDuration(conf, *job.Spec.ActiveDeadlineSeconds)

	log.Info("Starting build... but first, coffee!")
	log.Debug("Use image %s: %s", stack["name"], stack["image"])
	log.Debug("Starting job %s", buildJobName)
	json, err := prettyPrintJSON(job)
	if err == nil {
		log.Debug("Job spec: %v", json)
	} else {
		log.Debug("Error creating json representation of Job spec: %v", err)
	}
	jobsInterface := kubeClient.BatchV1().Jobs(conf.PodNamespace)

	newJob, err := jobsInterface.Create(context.TODO(), job, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("creating builder pod (%s)", err)
	}

	pw := k8s.NewPodWatcher(*kubeClient, conf.PodNamespace, builderPodLabelSelector(newJob.Name))
	stopCh := make(chan struct{})
	defer close(stopCh)
	go pw.Controller.Run(stopCh)

	if !cache.WaitForCacheSync(stopCh, pw.Controller.HasSynced) {
		return fmt.Errorf("pod watcher cache failed to sync for job %s", newJob.Name)
	}

	if err := waitForPod(pw, newJob.Name, conf.SessionIdleInterval(), conf.BuilderPodTickDuration(), jobWaitDuration); err != nil {
		return fmt.Errorf("watching events for builder pod startup (%s)", err)
	}

	builderPod, err := resolveBuilderPod(pw, newJob.Name)
	if err != nil {
		return err
	}

	logOptions := imagebuilderPodLogOptions()
	req := kubeClient.CoreV1().RESTClient().Get().Namespace(newJob.Namespace).Name(builderPod.Name).Resource("pods").SubResource("log").VersionedParams(
		&logOptions, scheme.ParameterCodec)

	rc, err := req.Stream(context.TODO())
	if err != nil {
		return fmt.Errorf("attempting to stream logs (%s)", err)
	}
	defer rc.Close()

	size, err := io.Copy(os.Stdout, rc)
	if err != nil {
		return fmt.Errorf("fetching builder logs (%s)", err)
	}
	log.Debug("size of streamed logs %v", size)

	log.Debug(
		"Waiting for the %s/%s pod to end. Checking every %s for %s",
		newJob.Namespace,
		newJob.Name,
		conf.BuilderPodTickDuration(),
		jobWaitDuration,
	)
	// check the state and exit code of the build pod.
	// if the code is not 0 return error
	if err := waitForPodEnd(pw, newJob.Name, conf.BuilderPodTickDuration(), jobWaitDuration); err != nil {
		return fmt.Errorf("error getting builder pod status (%s)", err)
	}
	log.Debug("Done")
	log.Debug("Checking for builder pod exit code")
	buildPod, err := kubeClient.CoreV1().Pods(newJob.Namespace).Get(context.TODO(), builderPod.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("error getting builder pod status (%s)", err)
	}

	if err := checkImagebuilderPodStatus(buildPod); err != nil {
		return err
	}
	log.Debug("Done")

	procfile, err := getProcfile(tmpDir)
	if err != nil {
		return err
	}
	dockerfile, err := getDockerfile(tmpDir, stack)
	if err != nil {
		return err
	}
	dryccfile, err := drycc.ParseDryccfile(filepath.Join(tmpDir, ".drycc"))
	if err != nil {
		return err
	}
	log.Info("Build complete.")

	quit := progress("...", conf.SessionIdleInterval())
	log.Info("Launching App...")
	release, err := hooks.CreateBuild(client, conf.Username, conf.App(), imageName, stack["name"], gitSha.Short(), procfile, dryccfile, dockerfile)
	quit <- true
	<-quit
	if controller.CheckAPICompat(client, err) != nil {
		return fmt.Errorf("the controller returned an error when publishing the release: %s", err)
	}

	log.Info("Done, %s:v%d deployed to Workflow\n", appName, release)
	log.Info("Use 'drycc open' to view this application in your browser\n")
	log.Info("To learn more, use 'drycc help' or visit https://www.drycc.dev/\n")

	return nil
}

func imagebuilderPodLogOptions() corev1.PodLogOptions {
	return corev1.PodLogOptions{Container: buildContainerName, Follow: true}
}

func imagebuilderInitContainerStatus(pod *corev1.Pod, name string) *corev1.ContainerStatus {
	if pod == nil {
		return nil
	}
	for index := range pod.Status.InitContainerStatuses {
		status := &pod.Status.InitContainerStatuses[index]
		if status.Name == name {
			return status
		}
	}
	return nil
}

func imagebuilderContainerStartupError(status *corev1.ContainerStatus) error {
	if status == nil {
		return nil
	}
	if terminated := status.State.Terminated; terminated != nil && terminated.ExitCode != 0 {
		return fmt.Errorf("%s exited with code %d, stopping build", status.Name, terminated.ExitCode)
	}
	waiting := status.State.Waiting
	if waiting == nil {
		return nil
	}
	if terminated := status.LastTerminationState.Terminated; terminated != nil && terminated.ExitCode != 0 {
		return fmt.Errorf("%s exited with code %d, stopping build; current state is %s: %s",
			status.Name, terminated.ExitCode, waiting.Reason, waiting.Message)
	}
	if waiting.Reason == "CrashLoopBackOff" {
		return fmt.Errorf("%s is waiting after a container crash, stopping build; current state is %s: %s",
			status.Name, waiting.Reason, waiting.Message)
	}
	return nil
}

func imagebuilderStartupProbePending(status *corev1.ContainerStatus) bool {
	return status != nil && status.State.Running != nil && (status.Started == nil || !*status.Started)
}

func checkImagebuilderPodStartupStatus(pod *corev1.Pod, includeProbe bool) error {
	for _, name := range []string{sourceContainerName, gatewayContainerName} {
		status := imagebuilderInitContainerStatus(pod, name)
		if err := imagebuilderContainerStartupError(status); err != nil {
			return err
		}
		if includeProbe && name == gatewayContainerName && imagebuilderStartupProbePending(status) {
			return fmt.Errorf("%s startup probe has not succeeded", gatewayContainerName)
		}
	}
	return nil
}

func checkImagebuilderPodStatus(pod *corev1.Pod) error {
	if pod == nil {
		return fmt.Errorf("build pod status is empty")
	}
	var sourceStatus, buildStatus *corev1.ContainerStatus
	for index := range pod.Status.InitContainerStatuses {
		status := &pod.Status.InitContainerStatuses[index]
		if status.Name == sourceContainerName {
			sourceStatus = status
		}
	}
	for index := range pod.Status.ContainerStatuses {
		status := &pod.Status.ContainerStatuses[index]
		if status.Name == buildContainerName {
			buildStatus = status
			break
		}
	}
	if sourceStatus != nil && sourceStatus.State.Terminated != nil && sourceStatus.State.Terminated.ExitCode != 0 {
		return fmt.Errorf("%s exited with code %d, stopping build", sourceContainerName, sourceStatus.State.Terminated.ExitCode)
	}
	if buildStatus != nil && buildStatus.State.Terminated != nil && buildStatus.State.Terminated.ExitCode != 0 {
		return fmt.Errorf("%s exited with code %d, stopping build", buildContainerName, buildStatus.State.Terminated.ExitCode)
	}
	buildSucceeded := pod.Status.Phase == corev1.PodSucceeded && buildStatus != nil &&
		buildStatus.State.Terminated != nil && buildStatus.State.Terminated.ExitCode == 0
	if !buildSucceeded {
		if err := checkImagebuilderPodStartupStatus(pod, true); err != nil {
			return err
		}
	}
	if len(pod.Status.InitContainerStatuses) == 0 && len(pod.Status.ContainerStatuses) == 0 && pod.Status.Phase == corev1.PodFailed {
		return fmt.Errorf("build pod failed: %s: %s", pod.Status.Reason, pod.Status.Message)
	}
	if buildStatus == nil || buildStatus.State.Terminated == nil {
		return fmt.Errorf("%s has no terminal status", buildContainerName)
	}
	if pod.Status.Phase == corev1.PodSucceeded {
		if sourceStatus == nil || sourceStatus.State.Terminated == nil {
			return fmt.Errorf("%s has no terminal status", sourceContainerName)
		}
		return nil
	}
	if pod.Status.Phase == corev1.PodFailed {
		if pod.Status.Reason != "" || pod.Status.Message != "" {
			return fmt.Errorf("build pod failed: %s: %s", pod.Status.Reason, pod.Status.Message)
		}
		return fmt.Errorf("build pod failed")
	}
	return fmt.Errorf("build pod is not terminal")
}

func redactImagebuilderJob(job *batchv1.Job) *batchv1.Job {
	if job == nil {
		return nil
	}
	redacted := job.DeepCopy()
	for _, containers := range [][]corev1.Container{
		redacted.Spec.Template.Spec.InitContainers,
		redacted.Spec.Template.Spec.Containers,
	} {
		for containerIndex := range containers {
			for envIndex := range containers[containerIndex].Env {
				if containers[containerIndex].Env[envIndex].Value != "" {
					containers[containerIndex].Env[envIndex].Value = "[REDACTED]"
				}
			}
		}
	}
	return redacted
}

func prettyPrintJSON(data any) (string, error) {
	switch job := data.(type) {
	case *batchv1.Job:
		data = redactImagebuilderJob(job)
	case batchv1.Job:
		data = redactImagebuilderJob(&job)
	}
	output := &bytes.Buffer{}
	if err := json.NewEncoder(output).Encode(data); err != nil {
		return "", err
	}
	formatted := &bytes.Buffer{}
	if err := json.Indent(formatted, output.Bytes(), "", "  "); err != nil {
		return "", err
	}
	return formatted.String(), nil
}

func getProcfile(dirName string) (dryccAPI.ProcessType, error) {
	procfile := dryccAPI.ProcessType{}
	file := fmt.Sprintf("%s/Procfile", dirName)
	if _, err := os.Stat(file); err == nil {
		rawProcFile, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("error in reading %s (%s)", file, err)
		}
		if err := yaml.Unmarshal(rawProcFile, &procfile); err != nil {
			return nil, fmt.Errorf("procfile %s is malformed (%s)", file, err)
		}
	}
	return procfile, nil
}

func getDockerfile(dirName string, stack map[string]string) (string, error) {
	if stack["name"] == "container" {
		file := fmt.Sprintf("%s/Dockerfile", dirName)
		if _, err := os.Stat(file); err == nil {
			rawDockerfile, err := os.ReadFile(file)
			if err != nil {
				return "", fmt.Errorf("error in reading %s (%s)", file, err)
			}
			return string(rawDockerfile), nil
		}
	}
	return "", nil
}

func builderPodLabelSelector(jobName string) string {
	return fmt.Sprintf("job-name=%s,heritage=drycc", jobName)
}

func resolveBuilderPod(pw *k8s.PodWatcher, jobName string) (*corev1.Pod, error) {
	selector := labels.Set{
		"job-name": jobName,
		"heritage": "drycc",
	}.AsSelector()
	pods, err := pw.Store.List(selector)
	if err != nil {
		return nil, fmt.Errorf("listing builder pods for job %s: %s", jobName, err)
	}
	if len(pods) == 0 {
		return nil, fmt.Errorf("no builder pod found in cache for job %s", jobName)
	}
	return pods[0], nil
}
