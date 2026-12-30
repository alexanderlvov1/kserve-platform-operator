/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Profile selects the embedded values layer applied on top of the KServe charts.
// +kubebuilder:validation:Enum=local;enterprise
type Profile string

// DeploymentMode selects how KServe serves InferenceServices.
// +kubebuilder:validation:Enum=RawDeployment;Serverless
type DeploymentMode string

const (
	// ProfileLocal targets small clusters such as kind.
	ProfileLocal Profile = "local"
	// ProfileEnterprise targets shared production clusters.
	ProfileEnterprise Profile = "enterprise"

	// DeploymentModeRaw uses plain Kubernetes Deployments.
	DeploymentModeRaw DeploymentMode = "RawDeployment"
	// DeploymentModeServerless uses Knative Serving.
	DeploymentModeServerless DeploymentMode = "Serverless"
)

// Condition types. All are always present in status.conditions.
const (
	ConditionReady                  = "Ready"
	ConditionPrerequisitesSatisfied = "PrerequisitesSatisfied"
	ConditionProgressing            = "Progressing"
	ConditionDegraded               = "Degraded"
	ConditionObservabilityReady     = "ObservabilityReady"
)

// Condition reasons.
const (
	ReasonPrerequisitesMissing    = "PrerequisitesMissing"
	ReasonInstalling              = "Installing"
	ReasonUpgrading               = "Upgrading"
	ReasonRollingBack             = "RollingBack"
	ReasonUpgradeFailed           = "UpgradeFailed"
	ReasonInstallFailed           = "InstallFailed"
	ReasonDriftRepairFailed       = "DriftRepairFailed"
	ReasonReleaseStuck            = "ReleaseStuck"
	ReasonRecoveredPendingRelease = "RecoveredPendingRelease"
	ReasonDowngradeRejected       = "DowngradeRejected"
	ReasonUninstallBlocked        = "UninstallBlocked"
	ReasonUninstallFailed         = "UninstallFailed"
	ReasonReconciled              = "Reconciled"
	ReasonDisabled                = "Disabled"
	ReasonNotReady                = "NotReady"
	ReasonNamespaceRejected       = "NamespaceRejected"
)

// GPUSpec configures GPU awareness. It never installs drivers.
type GPUSpec struct {
	// enabled adds GPU quota to bootstrapped namespaces and an informational capacity check.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// resourceName is the extended resource advertised by nodes, for example nvidia.com/gpu,
	// amd.com/gpu or gpu.intel.com/i915. It must be a domain-qualified name (domain/name); names in
	// kubernetes.io or requests. are reserved. GPU vendor neutrality is by this name only: the vendor
	// device plugin and serving runtime images are not chosen or installed by the operator.
	// +kubebuilder:default="nvidia.com/gpu"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?/[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="!(self.split('/')[0] == 'kubernetes.io' || self.split('/')[0].endsWith('.kubernetes.io'))",message="resourceName must not be in the kubernetes.io namespace"
	// +kubebuilder:validation:XValidation:rule="!self.startsWith('requests.')",message="resourceName must not start with requests."
	// +optional
	ResourceName string `json:"resourceName,omitempty"`
}

// ObservabilitySpec configures monitoring integration.
type ObservabilitySpec struct {
	// enabled installs ServiceMonitors and the Grafana dashboard ConfigMap.
	// Requires the Prometheus Operator CRDs as a prerequisite.
	// +optional
	Enabled bool `json:"enabled,omitempty"`
}

// NamespaceQuota overrides the profile's default per-namespace ResourceQuota.
type NamespaceQuota struct {
	// cpu is the total CPU requests allowed.
	// +optional
	CPU *resource.Quantity `json:"cpu,omitempty"`
	// memory is the total memory requests allowed.
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`
	// gpu is the total GPU requests allowed; used only when spec.gpu.enabled is true.
	// +optional
	GPU *resource.Quantity `json:"gpu,omitempty"`
}

// NamespaceSpec describes one team namespace to bootstrap.
type NamespaceSpec struct {
	// name is the namespace name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="!self.startsWith('kube-') && self != 'default'",message="reserved namespace names (kube-* and default) cannot be bootstrapped"
	// +required
	Name string `json:"name"`

	// quota overrides the profile's default ResourceQuota values.
	// +optional
	Quota *NamespaceQuota `json:"quota,omitempty"`
}

// KServePlatformSpec defines the desired state of KServePlatform.
type KServePlatformSpec struct {
	// version is the KServe chart version. Changing it is an upgrade; downgrades are rejected.
	// +required
	Version KServeVersion `json:"version"`

	// profile selects the values layer.
	// +kubebuilder:default=local
	// +optional
	Profile Profile `json:"profile,omitempty"`

	// deploymentMode selects RawDeployment or Serverless (Knative).
	// +kubebuilder:default=RawDeployment
	// +optional
	DeploymentMode DeploymentMode `json:"deploymentMode,omitempty"`

	// gpu configures GPU awareness.
	// +optional
	GPU GPUSpec `json:"gpu,omitzero"`

	// observability configures monitoring integration.
	// +optional
	Observability ObservabilitySpec `json:"observability,omitzero"`

	// namespaces lists team namespaces to bootstrap. Removing an entry never deletes the namespace.
	// The operator and KServe namespaces, and namespaces that already exist without having been
	// bootstrapped by this operator, are rejected and reported through the Degraded condition.
	// +listType=map
	// +listMapKey=name
	// +optional
	Namespaces []NamespaceSpec `json:"namespaces,omitempty"`
}

// PrerequisiteStatus reports one prerequisite check.
type PrerequisiteStatus struct {
	// name identifies the prerequisite.
	// +required
	Name string `json:"name"`
	// required is false for informational checks that never block Ready.
	// +required
	Required bool `json:"required"`
	// satisfied reports the check result.
	// +required
	Satisfied bool `json:"satisfied"`
	// message gives detail about the result.
	// +optional
	Message string `json:"message,omitempty"`
}

// FailedUpgrade records the last failed upgrade so it is not retried in a loop.
type FailedUpgrade struct {
	// version is the version that failed to install.
	// +required
	Version string `json:"version"`
	// generation is metadata.generation at the time of failure.
	// +required
	Generation int64 `json:"generation"`
	// time is when the failure was recorded.
	// +required
	Time metav1.Time `json:"time"`
	// attempts counts consecutive failures, driving exponential backoff.
	// +required
	Attempts int32 `json:"attempts"`
}

// DriftRepair records the last drift repair.
type DriftRepair struct {
	// time is when the repair ran.
	// +required
	Time metav1.Time `json:"time"`
	// objects lists the repaired objects as kind/namespace/name.
	// +optional
	Objects []string `json:"objects,omitempty"`
}

// KServePlatformStatus defines the observed state of KServePlatform.
type KServePlatformStatus struct {
	// observedGeneration is the metadata.generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// conditions holds Ready, PrerequisitesSatisfied, Progressing, Degraded and ObservabilityReady.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// installedVersion is the appVersion of the latest deployed kserve-resources release revision.
	// +optional
	InstalledVersion string `json:"installedVersion,omitempty"`

	// prerequisites reports each prerequisite check.
	// +listType=map
	// +listMapKey=name
	// +optional
	Prerequisites []PrerequisiteStatus `json:"prerequisites,omitempty"`

	// lastFailedUpgrade is set on UpgradeFailed and cleared by a successful upgrade.
	// +optional
	LastFailedUpgrade *FailedUpgrade `json:"lastFailedUpgrade,omitempty"`

	// lastDriftRepair records the most recent drift repair.
	// +optional
	LastDriftRepair *DriftRepair `json:"lastDriftRepair,omitempty"`

	// orphanedNamespaces lists bootstrapped namespaces no longer in spec.namespaces. They are never deleted.
	// +listType=set
	// +optional
	OrphanedNamespaces []string `json:"orphanedNamespaces,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'default'",message="KServePlatform is a singleton and must be named 'default'"
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="Installed",type=string,JSONPath=`.status.installedVersion`
// +kubebuilder:printcolumn:name="Profile",type=string,JSONPath=`.spec.profile`
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.deploymentMode`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// KServePlatform is the Schema for the kserveplatforms API.
type KServePlatform struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of KServePlatform
	// +required
	Spec KServePlatformSpec `json:"spec"`

	// status defines the observed state of KServePlatform
	// +optional
	Status KServePlatformStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// KServePlatformList contains a list of KServePlatform
type KServePlatformList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []KServePlatform `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &KServePlatform{}, &KServePlatformList{})
		return nil
	})
}
