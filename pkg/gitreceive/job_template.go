package gitreceive

import (
	"fmt"
	"os"
	"time"

	"github.com/drycc/controller-sdk-go/api"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	tarPath                = "TAR_PATH"
	debugKey               = "DRYCC_DEBUG"
	sourceVersion          = "SOURCE_VERSION"
	imagebuilderConfig     = "imagebuilder-config"
	imagebuilderConfigPath = "/etc/imagebuilder"
)

type imagebuilderJobInput struct {
	Name         string
	Namespace    string
	Image        string
	TarKey       string
	GitShortHash string
	OutputImage  string
	BuilderEnv   map[string]string
	AppValues    []api.ConfigValue
	Debug        bool
}

func hasImagebuilderConfigVolume(pod corev1.PodSpec) bool {
	for _, volume := range pod.Volumes {
		if volume.Name == imagebuilderConfig && volume.ConfigMap != nil && volume.ConfigMap.Name == imagebuilderConfig {
			return true
		}
	}
	return false
}

func hasImagebuilderConfigMount(container corev1.Container) bool {
	for _, mount := range container.VolumeMounts {
		if mount.Name == imagebuilderConfig && mount.MountPath == imagebuilderConfigPath && mount.ReadOnly {
			return true
		}
	}
	return false
}

func setJobEnv(container *corev1.Container, indexes map[string]int, env corev1.EnvVar) {
	if index, exists := indexes[env.Name]; exists {
		container.Env[index].Value = env.Value
		container.Env[index].ValueFrom = env.ValueFrom
		return
	}
	indexes[env.Name] = len(container.Env)
	container.Env = append(container.Env, env)
}

func validateImagebuilderJobTemplate(job *batchv1.Job) error {
	if job == nil {
		return fmt.Errorf("job template is empty")
	}
	if job.APIVersion != "batch/v1" || job.Kind != "Job" {
		return fmt.Errorf("job template must use batch/v1 and kind Job")
	}
	if len(job.Spec.Template.Spec.Containers) != 1 {
		return fmt.Errorf("job template must contain exactly one container")
	}
	if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds <= 0 {
		return fmt.Errorf("job template activeDeadlineSeconds must be positive")
	}
	if job.Spec.Template.Spec.Containers[0].Image != "" {
		return fmt.Errorf("job template must not set the builder image")
	}
	restartPolicy := job.Spec.Template.Spec.RestartPolicy
	if restartPolicy != corev1.RestartPolicyNever && restartPolicy != corev1.RestartPolicyOnFailure {
		return fmt.Errorf("job template restartPolicy must be Never or OnFailure")
	}
	if !hasImagebuilderConfigVolume(job.Spec.Template.Spec) {
		return fmt.Errorf("job template is missing the %s ConfigMap volume", imagebuilderConfig)
	}
	if !hasImagebuilderConfigMount(job.Spec.Template.Spec.Containers[0]) {
		return fmt.Errorf("job template requires a read-only %s mount at %s", imagebuilderConfig, imagebuilderConfigPath)
	}
	return nil
}

func loadImagebuilderJobTemplate(path string) (*batchv1.Job, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening job template %s: %w", path, err)
	}
	defer file.Close()

	job := new(batchv1.Job)
	if err := yaml.NewYAMLOrJSONDecoder(file, 4096).Decode(job); err != nil {
		return nil, fmt.Errorf("decoding job template %s: %w", path, err)
	}
	if err := validateImagebuilderJobTemplate(job); err != nil {
		return nil, fmt.Errorf("invalid job template %s: %w", path, err)
	}
	return job, nil
}

func newImagebuilderJob(template *batchv1.Job, input imagebuilderJobInput) (*batchv1.Job, error) {
	if err := validateImagebuilderJobTemplate(template); err != nil {
		return nil, err
	}
	job := template.DeepCopy()
	job.Name = input.Name
	job.Namespace = input.Namespace
	if job.Labels == nil {
		job.Labels = map[string]string{}
	}
	job.Labels["app"] = "drycc-imagebuilder"
	job.Labels["job-name"] = input.Name
	job.Labels["heritage"] = "drycc"
	if job.Spec.Template.Labels == nil {
		job.Spec.Template.Labels = map[string]string{}
	}
	job.Spec.Template.Labels["app"] = "drycc-imagebuilder"
	job.Spec.Template.Labels["job-name"] = input.Name
	job.Spec.Template.Labels["heritage"] = "drycc"

	container := &job.Spec.Template.Spec.Containers[0]
	container.Name = "drycc-imagebuilder"
	container.Image = input.Image
	// Last write wins, matching the previous ordering: template, global app
	// values, debug, core variables, then builder-provided environment. Each
	// name is emitted once, including collisions such as DRYCC_STACK.
	templateEnv := container.Env
	container.Env = nil
	envIndexes := map[string]int{}
	for _, env := range templateEnv {
		setJobEnv(container, envIndexes, env)
	}
	for _, value := range input.AppValues {
		if value.Group == "global" {
			setJobEnv(container, envIndexes, corev1.EnvVar{
				Name:  value.Name,
				Value: fmt.Sprintf("%v", value.Value),
			})
		}
	}
	if input.Debug {
		setJobEnv(container, envIndexes, corev1.EnvVar{Name: debugKey, Value: "1"})
	}
	for _, env := range []corev1.EnvVar{
		{Name: tarPath, Value: input.TarKey},
		{Name: sourceVersion, Value: input.GitShortHash},
		{Name: "IMAGE_NAME", Value: input.OutputImage},
	} {
		setJobEnv(container, envIndexes, env)
	}
	for key, value := range input.BuilderEnv {
		setJobEnv(container, envIndexes, corev1.EnvVar{Name: key, Value: value})
	}
	return job, nil
}

func imagebuilderJobWaitDuration(config *Config, deadlineSeconds int64) time.Duration {
	waitDuration := config.BuilderPodWaitDuration()
	deadlineDuration := time.Duration(deadlineSeconds) * time.Second
	if waitDuration < deadlineDuration {
		return deadlineDuration
	}
	return waitDuration
}
