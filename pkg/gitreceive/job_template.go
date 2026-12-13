package gitreceive

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/drycc/controller-sdk-go/api"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	tarPath                   = "TAR_PATH"
	debugKey                  = "DRYCC_DEBUG"
	sourceVersion             = "SOURCE_VERSION"
	imageName                 = "IMAGE_NAME"
	gatewayHost               = "GATEWAY_HOST"
	gatewayUser               = "GATEWAY_USER"
	gatewayPass               = "GATEWAY_PASS"
	sourceContainerName       = "drycc-imagebuilder-source"
	gatewayContainerName      = "drycc-imagebuilder-registry"
	buildContainerName        = "drycc-imagebuilder"
	imagebuilderConfig        = "imagebuilder-config"
	imagebuilderConfigPath    = "/etc/imagebuilder"
	imagebuilderWorkspace     = "imagebuilder-source"
	imagebuilderWorkspacePath = "/workspace"
	registryTLSVolume         = "drycc-registry-tls"
	registryTLSMountPath      = "/etc/imagebuilder/tls"
	registryLocation          = "DRYCC_REGISTRY_LOCATION"
	registryProxyHost         = "DRYCC_REGISTRY_PROXY_HOST"
	stackName                 = "DRYCC_STACK"
	gatewayProbeCommand       = `curl -s -o /dev/null -u "${GATEWAY_USER}:${GATEWAY_PASS}" "http://${GATEWAY_HOST}/v2/"`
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

func volumeByName(pod corev1.PodSpec, name string) *corev1.Volume {
	for index := range pod.Volumes {
		if pod.Volumes[index].Name == name {
			return &pod.Volumes[index]
		}
	}
	return nil
}

func hasPublicImagebuilderConfigVolume(pod corev1.PodSpec) bool {
	volume := volumeByName(pod, imagebuilderConfig)
	if volume == nil || volume.ConfigMap == nil || volume.ConfigMap.Name != imagebuilderConfig {
		return false
	}
	expected := map[string]bool{"buildpacks": true, "lifecycle": true, "registries.conf": true}
	if len(volume.ConfigMap.Items) != len(expected) {
		return false
	}
	for _, item := range volume.ConfigMap.Items {
		if !expected[item.Key] || item.Path != item.Key {
			return false
		}
	}
	return true
}

func hasImagebuilderConfigMount(container corev1.Container) bool {
	for _, mount := range container.VolumeMounts {
		if mount.Name == imagebuilderConfig && mount.MountPath == imagebuilderConfigPath && mount.ReadOnly {
			return true
		}
	}
	return false
}

func hasWorkspaceMount(container corev1.Container) bool {
	for _, mount := range container.VolumeMounts {
		if mount.Name == imagebuilderWorkspace && mount.MountPath == imagebuilderWorkspacePath && !mount.ReadOnly {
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

func resetJobEnv(container *corev1.Container) map[string]int {
	templateEnv := container.Env
	container.Env = nil
	indexes := map[string]int{}
	for _, env := range templateEnv {
		setJobEnv(container, indexes, env)
	}
	return indexes
}

func isLongLivedCredential(name string) bool {
	switch name {
	case "DRYCC_STORAGE_ACCESSKEY", "DRYCC_STORAGE_SECRETKEY", "DRYCC_REGISTRY_USERNAME", "DRYCC_REGISTRY_PASSWORD":
		return true
	default:
		return false
	}
}

func setBuilderJobEnv(container *corev1.Container, indexes map[string]int, env corev1.EnvVar) error {
	index, exists := indexes[env.Name]
	if isLongLivedCredential(env.Name) {
		if !exists || container.Env[index].ValueFrom == nil || container.Env[index].ValueFrom.SecretKeyRef == nil {
			return fmt.Errorf("job template must provide %s with a secretKeyRef", env.Name)
		}
		return nil
	}
	if exists && container.Env[index].ValueFrom != nil && container.Env[index].ValueFrom.SecretKeyRef != nil {
		return nil
	}
	setJobEnv(container, indexes, env)
	return nil
}

func sortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func isBuildForbiddenEnv(name string) bool {
	if name == tarPath || name == sourceVersion {
		return true
	}
	if strings.HasPrefix(name, "DRYCC_STORAGE_") {
		return true
	}
	return strings.HasPrefix(name, "DRYCC_REGISTRY_") && name != registryLocation
}

func isBuildAppValueAllowed(name string) bool {
	if isBuildForbiddenEnv(name) || name == imageName || strings.HasPrefix(name, "GATEWAY_") {
		return false
	}
	return true
}

func secretRefIs(ref *corev1.SecretKeySelector, name, key string) bool {
	return ref != nil && ref.Name == name && ref.Key == key
}

func hasAllowedRoleSecretRef(containerName, envName string, ref *corev1.SecretKeySelector) bool {
	if containerName == sourceContainerName {
		switch envName {
		case "DRYCC_STORAGE_BUCKET":
			return secretRefIs(ref, "builder-secret", "storage-bucket")
		case "DRYCC_STORAGE_ENDPOINT":
			return secretRefIs(ref, "builder-secret", "storage-endpoint")
		case "DRYCC_STORAGE_ACCESSKEY":
			return secretRefIs(ref, "builder-secret", "storage-accesskey") || secretRefIs(ref, "storage-creds", "accesskey")
		case "DRYCC_STORAGE_SECRETKEY":
			return secretRefIs(ref, "builder-secret", "storage-secretkey") || secretRefIs(ref, "storage-creds", "secretkey")
		case "DRYCC_STORAGE_PATH_STYLE":
			return secretRefIs(ref, "builder-secret", "storage-path-style")
		}
	}
	if containerName == gatewayContainerName {
		switch envName {
		case "DRYCC_REGISTRY_HOST":
			return secretRefIs(ref, "builder-secret", "registry-host")
		case "DRYCC_REGISTRY_USERNAME":
			return secretRefIs(ref, "builder-secret", "registry-username") || secretRefIs(ref, "registry-secret", "username")
		case "DRYCC_REGISTRY_PASSWORD":
			return secretRefIs(ref, "builder-secret", "registry-password") || secretRefIs(ref, "registry-secret", "password")
		}
	}
	return false
}

func validateRoleValueFrom(container corev1.Container) error {
	for _, env := range container.Env {
		if env.ValueFrom == nil {
			continue
		}
		if container.Name == buildContainerName {
			return fmt.Errorf("build container environment %s must not use valueFrom", env.Name)
		}
		valueFrom := env.ValueFrom
		if valueFrom.SecretKeyRef == nil || valueFrom.ConfigMapKeyRef != nil || valueFrom.FieldRef != nil || valueFrom.ResourceFieldRef != nil ||
			!hasAllowedRoleSecretRef(container.Name, env.Name, valueFrom.SecretKeyRef) {
			return fmt.Errorf("%s environment %s valueFrom must use an allowed secretKeyRef identity and key", container.Name, env.Name)
		}
	}
	return nil
}

func validateRoleEnvIsolation(source, gateway, build corev1.Container) error {
	for _, container := range []corev1.Container{source, gateway, build} {
		if len(container.EnvFrom) != 0 {
			return fmt.Errorf("%s must not use envFrom", container.Name)
		}
		if err := validateRoleValueFrom(container); err != nil {
			return err
		}
	}
	for _, env := range source.Env {
		if env.Name != tarPath && !strings.HasPrefix(env.Name, "DRYCC_STORAGE_") {
			return fmt.Errorf("source container receives only TAR_PATH and storage configuration, not %s", env.Name)
		}
	}
	for _, env := range gateway.Env {
		switch env.Name {
		case gatewayHost, gatewayUser, gatewayPass, imageName, registryLocation,
			"DRYCC_REGISTRY_HOST", "DRYCC_REGISTRY_USERNAME", "DRYCC_REGISTRY_PASSWORD":
			continue
		default:
			return fmt.Errorf("gateway container must not receive %s", env.Name)
		}
	}
	for _, env := range build.Env {
		if isBuildForbiddenEnv(env.Name) {
			return fmt.Errorf("build container must not receive %s", env.Name)
		}
	}
	for _, container := range []corev1.Container{source, gateway, build} {
		for _, env := range container.Env {
			if isLongLivedCredential(env.Name) && (env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil) {
				return fmt.Errorf("job template must provide %s with a secretKeyRef", env.Name)
			}
		}
	}
	return nil
}

func hasRoleCommand(container corev1.Container, roleCommand string) bool {
	return slices.Equal(container.Command, []string{"init-stack"}) &&
		slices.Equal(container.Args, []string{"/bin/sh", "-c", "exec /imagebuilder/prebuild " + roleCommand})
}

func validateVolumeIsolation(job *batchv1.Job, source, gateway, build corev1.Container) error {
	pod := job.Spec.Template.Spec
	for _, volume := range pod.Volumes {
		switch volume.Name {
		case imagebuilderConfig, imagebuilderWorkspace, registryTLSVolume:
		default:
			return fmt.Errorf("job template contains unsupported shared volume %s", volume.Name)
		}
	}
	if !hasPublicImagebuilderConfigVolume(pod) {
		return fmt.Errorf("job template must expose only public imagebuilder config (buildpacks, lifecycle, registries.conf)")
	}
	workspace := volumeByName(pod, imagebuilderWorkspace)
	if workspace == nil || workspace.EmptyDir == nil {
		return fmt.Errorf("job template requires an emptyDir workspace volume %s", imagebuilderWorkspace)
	}
	if len(source.VolumeMounts) != 1 || !hasWorkspaceMount(source) {
		return fmt.Errorf("source container requires only a writable workspace mount")
	}
	for _, mount := range gateway.VolumeMounts {
		if mount.MountPath == imagebuilderWorkspacePath {
			return fmt.Errorf("gateway must not mount the workspace")
		}
	}
	if len(gateway.VolumeMounts) > 1 {
		return fmt.Errorf("gateway mounts may include only the public registry CA")
	}
	if len(gateway.VolumeMounts) == 1 {
		mount := gateway.VolumeMounts[0]
		caVolume := volumeByName(pod, registryTLSVolume)
		if mount.Name != registryTLSVolume || mount.MountPath != registryTLSMountPath || !mount.ReadOnly ||
			caVolume == nil || caVolume.Secret == nil || caVolume.Secret.SecretName != registryTLSVolume ||
			len(caVolume.Secret.Items) != 1 || caVolume.Secret.Items[0].Key != "ca.crt" || caVolume.Secret.Items[0].Path != "ca.crt" {
			return fmt.Errorf("gateway mounts may include only drycc-registry-tls/ca.crt at %s", registryTLSMountPath)
		}
	}
	if len(build.VolumeMounts) != 2 || !hasImagebuilderConfigMount(build) || !hasWorkspaceMount(build) {
		return fmt.Errorf("build container requires only public imagebuilder config and a writable workspace")
	}
	return nil
}

func hasAuthenticatedGatewayProbe(probe *corev1.Probe) bool {
	return probe != nil && probe.Exec != nil && probe.HTTPGet == nil && probe.TCPSocket == nil && probe.GRPC == nil &&
		slices.Equal(probe.Exec.Command, []string{"/bin/sh", "-c", gatewayProbeCommand})
}

func validateImagebuilderJobTemplate(job *batchv1.Job) error {
	if job == nil {
		return fmt.Errorf("job template is empty")
	}
	if job.APIVersion != "batch/v1" || job.Kind != "Job" {
		return fmt.Errorf("job template must use batch/v1 and kind Job")
	}
	if len(job.Spec.Template.Spec.InitContainers) != 2 || len(job.Spec.Template.Spec.Containers) != 1 {
		return fmt.Errorf("job template requires two init containers and exactly one main container; legacy single-container templates are not supported")
	}
	if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds <= 0 {
		return fmt.Errorf("job template activeDeadlineSeconds must be positive")
	}
	restartPolicy := job.Spec.Template.Spec.RestartPolicy
	if restartPolicy != corev1.RestartPolicyNever && restartPolicy != corev1.RestartPolicyOnFailure {
		return fmt.Errorf("job template restartPolicy must be Never or OnFailure")
	}
	if job.Spec.Template.Spec.ShareProcessNamespace != nil && *job.Spec.Template.Spec.ShareProcessNamespace {
		return fmt.Errorf("job template must not enable shareProcessNamespace")
	}

	source := job.Spec.Template.Spec.InitContainers[0]
	gateway := job.Spec.Template.Spec.InitContainers[1]
	build := job.Spec.Template.Spec.Containers[0]
	if source.Name != sourceContainerName {
		return fmt.Errorf("first init container must be %s", sourceContainerName)
	}
	if gateway.Name != gatewayContainerName {
		return fmt.Errorf("second init container must be %s", gatewayContainerName)
	}
	if build.Name != buildContainerName {
		return fmt.Errorf("main container must be %s", buildContainerName)
	}
	if source.RestartPolicy != nil {
		return fmt.Errorf("%s must be a regular init container", sourceContainerName)
	}
	if gateway.RestartPolicy == nil || *gateway.RestartPolicy != corev1.ContainerRestartPolicyAlways {
		return fmt.Errorf("%s must be a native sidecar with restartPolicy Always", gatewayContainerName)
	}
	if gateway.StartupProbe == nil {
		return fmt.Errorf("%s requires a startupProbe", gatewayContainerName)
	}
	if !hasAuthenticatedGatewayProbe(gateway.StartupProbe) {
		return fmt.Errorf("%s startupProbe must use the authenticated loopback /v2/ exec probe", gatewayContainerName)
	}
	if gateway.ReadinessProbe == nil {
		return fmt.Errorf("%s requires a readinessProbe", gatewayContainerName)
	}
	if !hasAuthenticatedGatewayProbe(gateway.ReadinessProbe) {
		return fmt.Errorf("%s readinessProbe must use the authenticated loopback /v2/ exec probe", gatewayContainerName)
	}
	for _, container := range []corev1.Container{source, gateway, build} {
		if container.Image != "" {
			return fmt.Errorf("job template must not set images; builder selects one image for every role")
		}
	}
	if !hasRoleCommand(source, "/imagebuilder/fetch-source") {
		return fmt.Errorf("%s must execute /imagebuilder/prebuild /imagebuilder/fetch-source", sourceContainerName)
	}
	if !hasRoleCommand(gateway, "/imagebuilder/registry") {
		return fmt.Errorf("%s must execute /imagebuilder/prebuild /imagebuilder/registry", gatewayContainerName)
	}
	if !hasRoleCommand(build, "/imagebuilder/build") {
		return fmt.Errorf("%s must execute /imagebuilder/prebuild /imagebuilder/build", buildContainerName)
	}
	if err := validateVolumeIsolation(job, source, gateway, build); err != nil {
		return err
	}
	return validateRoleEnvIsolation(source, gateway, build)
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

func randomGatewayValue() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generating gateway credential: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func generateGatewayCredentials() (string, string, error) {
	username, err := randomGatewayValue()
	if err != nil {
		return "", "", err
	}
	password, err := randomGatewayValue()
	if err != nil {
		return "", "", err
	}
	return username, password, nil
}

func templateEnvValue(container corev1.Container, name string) string {
	for _, env := range container.Env {
		if env.Name == name {
			return env.Value
		}
	}
	return ""
}

func resolveGatewayHost(gateway, build corev1.Container, input imagebuilderJobInput) (string, error) {
	gatewayTemplateHost := templateEnvValue(gateway, gatewayHost)
	buildTemplateHost := templateEnvValue(build, gatewayHost)
	if gatewayTemplateHost != "" && buildTemplateHost != "" && gatewayTemplateHost != buildTemplateHost {
		return "", fmt.Errorf("gateway and build template GATEWAY_HOST values must match")
	}
	host := input.BuilderEnv[registryProxyHost]
	if host == "" {
		host = gatewayTemplateHost
	}
	if host == "" {
		host = buildTemplateHost
	}
	hostname, port, err := net.SplitHostPort(host)
	if err != nil || hostname != "127.0.0.1" {
		return "", fmt.Errorf("GATEWAY_HOST must use 127.0.0.1:<port>")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return "", fmt.Errorf("GATEWAY_HOST must use a valid TCP port")
	}
	if input.BuilderEnv[registryLocation] == "on-cluster" && !strings.HasPrefix(input.OutputImage, host+"/") {
		return "", fmt.Errorf("GATEWAY_HOST must match the registry proxy in IMAGE_NAME")
	}
	return host, nil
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

	source := &job.Spec.Template.Spec.InitContainers[0]
	gateway := &job.Spec.Template.Spec.InitContainers[1]
	build := &job.Spec.Template.Spec.Containers[0]
	for _, container := range []*corev1.Container{source, gateway, build} {
		container.Image = input.Image
	}
	sourceEnv := resetJobEnv(source)
	gatewayEnv := resetJobEnv(gateway)
	buildEnv := resetJobEnv(build)

	setJobEnv(source, sourceEnv, corev1.EnvVar{Name: tarPath, Value: input.TarKey})
	for _, key := range sortedEnvKeys(input.BuilderEnv) {
		if strings.HasPrefix(key, "DRYCC_STORAGE_") {
			if err := setBuilderJobEnv(source, sourceEnv, corev1.EnvVar{Name: key, Value: input.BuilderEnv[key]}); err != nil {
				return nil, err
			}
		}
	}

	setJobEnv(gateway, gatewayEnv, corev1.EnvVar{Name: imageName, Value: input.OutputImage})
	for _, key := range sortedEnvKeys(input.BuilderEnv) {
		switch key {
		case registryLocation, "DRYCC_REGISTRY_HOST", "DRYCC_REGISTRY_USERNAME", "DRYCC_REGISTRY_PASSWORD":
			if err := setBuilderJobEnv(gateway, gatewayEnv, corev1.EnvVar{Name: key, Value: input.BuilderEnv[key]}); err != nil {
				return nil, err
			}
		}
	}

	for _, value := range input.AppValues {
		if value.Group == "global" && isBuildAppValueAllowed(value.Name) {
			setJobEnv(build, buildEnv, corev1.EnvVar{Name: value.Name, Value: fmt.Sprintf("%v", value.Value)})
		}
	}
	if input.Debug {
		setJobEnv(build, buildEnv, corev1.EnvVar{Name: debugKey, Value: "1"})
	}
	setJobEnv(build, buildEnv, corev1.EnvVar{Name: imageName, Value: input.OutputImage})
	for _, key := range []string{stackName, registryLocation} {
		if value, exists := input.BuilderEnv[key]; exists {
			setJobEnv(build, buildEnv, corev1.EnvVar{Name: key, Value: value})
		}
	}

	host, err := resolveGatewayHost(*gateway, *build, input)
	if err != nil {
		return nil, err
	}
	username, password, err := generateGatewayCredentials()
	if err != nil {
		return nil, err
	}
	for _, container := range []*corev1.Container{gateway, build} {
		indexes := gatewayEnv
		if container == build {
			indexes = buildEnv
		}
		setJobEnv(container, indexes, corev1.EnvVar{Name: gatewayHost, Value: host})
		setJobEnv(container, indexes, corev1.EnvVar{Name: gatewayUser, Value: username})
		setJobEnv(container, indexes, corev1.EnvVar{Name: gatewayPass, Value: password})
	}
	if err := validateRoleEnvIsolation(*source, *gateway, *build); err != nil {
		return nil, err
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
