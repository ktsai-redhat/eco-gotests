package rdscorecommon

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rh-ecosystem-edge/eco-goinfra/pkg/deployment"
	"github.com/rh-ecosystem-edge/eco-goinfra/pkg/pod"
	"github.com/rh-ecosystem-edge/eco-gotests/tests/system-tests/internal/apiobjectshelper"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/klog/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/rh-ecosystem-edge/eco-gotests/tests/system-tests/rdscore/internal/rdscoreinittools"
	"github.com/rh-ecosystem-edge/eco-gotests/tests/system-tests/rdscore/internal/rdscoreparams"
)

const (
	// Names of deployments.
	nropDeploy1Name = "rdscore-nrop-one"
	nropDeploy2Name = "rdscore-nrop-two"
	// Container names within deployments.
	nropContainerOneName = "nrop-one"
	nropContainerTwoName = "nrop-two"
	// Labels for deployments.
	nropDeployOneLabel = "rds-core-nrop=nrop-deploy-one"
	nropDeployTwoLabel = "rds-core-nrop=nrop-deploy-two"
	// topologyAffinityError is the pod status reason kubelet sets when the Topology Manager
	// cannot satisfy a Guaranteed pod's request from a single NUMA zone. The pod object is left
	// behind in the Failed phase and the ReplicaSet creates a replacement, so a deployment can
	// reach Ready while still having been placed on unsuitable nodes several times first.
	topologyAffinityError = "TopologyAffinityError"
	// cpusetCmd reads the CPUs the container was actually pinned to, trying the cgroup v2 path
	// first and falling back to cgroup v1.
	cpusetCmd = "cat /sys/fs/cgroup/cpuset.cpus.effective 2>/dev/null || cat /sys/fs/cgroup/cpuset/cpuset.cpus"
	// numaZonesCmd reports the CPUs belonging to each NUMA zone of the host the pod landed on.
	// sysfs is not namespaced, so a container sees the node's real topology.
	numaZonesCmd = "grep . /sys/devices/system/node/node*/cpulist"
)

func defineNROPContainer(cName, cImage string, cCmd []string,
	cRequests, cLimits map[string]string) *pod.ContainerBuilder {
	nContainer := pod.NewContainerBuilder(cName, cImage, cCmd)

	if len(cRequests) != 0 {
		klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Processing container's requests")

		containerRequests := corev1.ResourceList{}

		for key, val := range cRequests {
			klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Parsing container's request: %q - %q", key, val)

			containerRequests[corev1.ResourceName(key)] = resource.MustParse(val)
		}

		nContainer = nContainer.WithCustomResourcesRequests(containerRequests)
	}

	if len(cLimits) != 0 {
		klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Processing container's limits")

		containerLimits := corev1.ResourceList{}

		for key, val := range cLimits {
			klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Parsing container's limit: %q - %q", key, val)

			containerLimits[corev1.ResourceName(key)] = resource.MustParse(val)
		}

		nContainer = nContainer.WithCustomResourcesLimits(containerLimits)
	}

	klog.V(rdscoreparams.RDSCoreLogLevel).Infof("%q container's  definition:\n%#v", cName, nContainer)

	return nContainer
}

func defineNROPDeployment(containerConfig *corev1.Container, deployName, deployNs, deployScheduler string,
	deployLabels, nodeSelector map[string]string) *deployment.Builder {
	klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Defining deployment %q in %q ns", deployName, deployNs)

	By("Defining NROP deployment")

	deployNROP := deployment.NewBuilder(APIClient, deployName, deployNs, deployLabels, *containerConfig)

	By("Adding NodeSelector to the deployment")

	deployNROP = deployNROP.WithNodeSelector(nodeSelector)

	By("Setting Replicas count")

	deployNROP = deployNROP.WithReplicas(int32(1))

	By("Setting Scheduler")

	deployNROP = deployNROP.WithSchedulerName(deployScheduler)

	if len(RDSCoreConfig.WlkdNROPTolerationList) > 0 {
		By("Adding TaintToleration")

		for _, toleration := range RDSCoreConfig.WlkdNROPTolerationList {
			klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Adding toleration: %v", toleration)

			deployNROP = deployNROP.WithToleration(toleration)
		}
	}

	return deployNROP
}

// VerifyNROPWorkload deploys workload with NROP scheduler.
func VerifyNROPWorkload(ctx SpecContext) {
	createNROPWorkload(nropDeploy1Name, nropContainerOneName, nropDeployOneLabel)
}

// createNROPWorkload recreates a deployment pinned to the NUMA-aware scheduler and waits for it
// to become Ready. Both the long-lived survivor workload and the per-phase probe go through
// here, so they differ only by deployment, container and label name; the namespace, image,
// command, resources and node selector are shared.
func createNROPWorkload(deployName, containerName, deployLabel string) {
	By("Checking NROP deployment doesn't exist")

	deleteDeployments(deployName, RDSCoreConfig.WlkdNROPOneNS)

	By(fmt.Sprintf("Ensuring pods from %q deployment are gone", deployName))

	klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Ensuring pods from %q deployment in %q namespace are gone",
		deployName, RDSCoreConfig.WlkdNROPOneNS)

	// Deleting the deployment cascades to its ReplicaSet and pods, including any left behind in
	// the Failed phase, so once this returns the namespace holds no pods under this label and a
	// TopologyAffinityError found later can only have come from the deployment created below.
	err := apiobjectshelper.EnsureAllPodsRemoved(
		APIClient,
		RDSCoreConfig.WlkdNROPOneNS,
		deployLabel)
	Expect(err).ToNot(HaveOccurred(),
		fmt.Sprintf("Failed to ensure pods from %q deployment are removed from %q namespace",
			deployName, RDSCoreConfig.WlkdNROPOneNS))

	By("Defining container configuration")

	deployContainer := defineNROPContainer(containerName, RDSCoreConfig.WlkdNROPDeployOneImage,
		RDSCoreConfig.WlkdNROPDeployOneCmd, RDSCoreConfig.WldkNROPDeployOneResRequests,
		RDSCoreConfig.WldkNROPDeployOneResLimits)

	By("Reseting SecurityContext")

	deployContainer = deployContainer.WithSecurityContext(&corev1.SecurityContext{RunAsGroup: nil, RunAsUser: nil})

	By("Obtaining container definition")

	deployContainerCfg, err := deployContainer.GetContainerCfg()
	Expect(err).ToNot(HaveOccurred(), "Failed to get container definition")

	By(fmt.Sprintf("Defining %q deployment configuration", deployName))

	deployLabels := map[string]string{
		strings.Split(deployLabel, "=")[0]: strings.Split(deployLabel, "=")[1]}

	deploy := defineNROPDeployment(deployContainerCfg,
		deployName,
		RDSCoreConfig.WlkdNROPOneNS,
		RDSCoreConfig.NROPSchedulerName,
		deployLabels,
		RDSCoreConfig.WlkdNROPDeployOneSelector)

	By(fmt.Sprintf("Creating NROP deployment %q", deployName))

	_, err = deploy.CreateAndWaitUntilReady(5 * time.Minute)
	Expect(err).ToNot(HaveOccurred(),
		fmt.Sprintf("Failed to create deployment %s: %v", deployName, err))
}

// VerifyNROPWorkloadAvailable verifies NUMA-aware workload is in Ready state.
func VerifyNROPWorkloadAvailable(ctx SpecContext) {
	klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Verify NUMA-aware workload is Ready")

	var (
		deploy *deployment.Builder
		err    error
	)

	Eventually(func() bool {
		deploy, err = deployment.Pull(APIClient, nropDeploy1Name, RDSCoreConfig.WlkdNROPOneNS)
		if err != nil {
			klog.V(rdscoreparams.RDSCoreLogLevel).Infof(
				"Error pulling deployment %q from %q namespace",
				nropDeploy1Name, RDSCoreConfig.WlkdNROPOneNS)

			return false
		}

		klog.V(rdscoreparams.RDSCoreLogLevel).Infof(
			"Successfully pulled in deployment %q from %q namespace",
			nropDeploy1Name, RDSCoreConfig.WlkdNROPOneNS)

		return true
	}).WithContext(ctx).WithPolling(3*time.Second).WithTimeout(1*time.Minute).Should(BeTrue(),
		fmt.Sprintf("Error retrieving deployment %q from %q namespace",
			nropDeploy1Name, RDSCoreConfig.WlkdNROPOneNS))

	By("Asserting deployment is Ready")
	Expect(deploy.IsReady(1*time.Minute)).To(BeTrue(),
		fmt.Sprintf("Deployment %q in %q namespace is not READY",
			nropDeploy1Name, RDSCoreConfig.WlkdNROPOneNS))

	By("Asserting pods are READY")

	nropPods := findPodWithSelector(RDSCoreConfig.WlkdNROPOneNS, nropDeployOneLabel)

	Expect(len(nropPods)).NotTo(BeZero(),
		fmt.Sprintf("Failed to find pods matching %q label", nropDeployOneLabel))

	for _, _pod := range nropPods {
		klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Processing pod %q", _pod.Definition.Name)

		Expect(_pod.WaitUntilReady(1*time.Minute)).ShouldNot(HaveOccurred(),
			fmt.Sprintf("Pod %q in %q namespace isn't READY",
				_pod.Definition.Name, _pod.Definition.Namespace))
	}
}

// VerifyNROPWorkloadAligned recreates the probe workload and asserts the NUMA-aware scheduler
// placed it somewhere the Topology Manager could align it on a single NUMA zone.
//
// Reaching Ready is not sufficient on its own. The Topology Manager rejects a Guaranteed pod it
// cannot align, so a mis-scheduled pod is never observed running unaligned; it is observed as a
// Failed pod plus a ReplicaSet-created replacement. A deployment that bounced across several
// unsuitable nodes still ends up Ready. This asserts both that the placement was right the first
// time and that the CPUs the container actually received all come from one zone.
//
// The probe is recreated rather than inspected in place: once a pod is running the scheduler is
// out of the loop, so an already-running pod proves nothing about the scheduler's current health.
// Call this at each phase of an upgrade to re-exercise the scheduling decision.
func VerifyNROPWorkloadAligned(ctx SpecContext) {
	By("Recreating the NUMA-aware probe workload to exercise the scheduler")

	createNROPWorkload(nropDeploy2Name, nropContainerTwoName, nropDeployTwoLabel)

	verifyNoTopologyAffinityErrors(RDSCoreConfig.WlkdNROPOneNS, nropDeployTwoLabel)
	verifyNROPPodsAligned(nropDeployTwoLabel)
}

// VerifyNROPSurvivorAligned asserts the long-lived NUMA-aware workload created before the upgrade
// is still running and still NUMA aligned.
//
// This is the complement to VerifyNROPWorkloadAligned: it never recreates anything, so it answers
// whether the operator keeps serving workloads that were already placed. During the control plane
// phase of an upgrade the worker pools are paused and the survivor should not move at all; once
// the worker pools are unpaused its node drains and it is genuinely rescheduled, which makes this
// a second alignment data point on an upgraded cluster. The pod may legitimately come back on a
// different node and a different zone, so alignment is asserted against whichever single zone it
// landed on, never against its previous one.
func VerifyNROPSurvivorAligned(ctx SpecContext) {
	By("Asserting the long-lived NUMA-aware workload is still available")

	VerifyNROPWorkloadAvailable(ctx)

	verifyNROPPodsAligned(nropDeployOneLabel)
}

// verifyNROPPodsAligned asserts every Running pod under the label has not restarted and holds
// CPUs from a single NUMA zone.
func verifyNROPPodsAligned(podLabel string) {
	nropPods := findPodWithSelector(RDSCoreConfig.WlkdNROPOneNS, podLabel)
	Expect(len(nropPods)).NotTo(BeZero(),
		fmt.Sprintf("Failed to find pods matching %q label", podLabel))

	runningPods := 0

	for _, nropPod := range nropPods {
		if nropPod.Definition.Status.Phase != corev1.PodRunning {
			klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Skipping pod %q in %q phase",
				nropPod.Definition.Name, nropPod.Definition.Status.Phase)

			continue
		}

		runningPods++

		// A container restart is a different failure from an admission rejection: the Topology
		// Manager kills the pod before any container starts, leaving restartCount at 0, so this
		// catches crash loops rather than misalignment.
		for _, containerStatus := range nropPod.Definition.Status.ContainerStatuses {
			Expect(containerStatus.RestartCount).To(BeNumerically("==", 0),
				fmt.Sprintf("Container %q in pod %q restarted %d times",
					containerStatus.Name, nropPod.Definition.Name, containerStatus.RestartCount))
		}

		verifyPodNUMAAligned(nropPod)
	}

	Expect(runningPods).NotTo(BeZero(),
		fmt.Sprintf("Found no Running pods matching %q label in %q namespace",
			podLabel, RDSCoreConfig.WlkdNROPOneNS))
}

// verifyNoTopologyAffinityErrors asserts the scheduler never placed the workload on a node where
// the Topology Manager had to reject it. Deleting the deployment cascades to its ReplicaSet and
// pods, so any matching Failed pod found here was left behind by the current run.
func verifyNoTopologyAffinityErrors(nsName, podLabel string) {
	By("Asserting no pods were rejected with TopologyAffinityError")

	failedPods, err := pod.List(APIClient, nsName, metav1.ListOptions{
		LabelSelector: podLabel,
		FieldSelector: "status.phase=Failed",
	})
	Expect(err).ToNot(HaveOccurred(),
		fmt.Sprintf("Failed to list Failed pods matching %q in %q namespace", podLabel, nsName))

	rejected := []string{}

	for _, failedPod := range failedPods {
		if failedPod.Definition.Status.Reason == topologyAffinityError {
			klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Pod %q was rejected on node %q: %s",
				failedPod.Definition.Name, failedPod.Definition.Spec.NodeName, failedPod.Definition.Status.Message)

			rejected = append(rejected,
				fmt.Sprintf("%s (node %s)", failedPod.Definition.Name, failedPod.Definition.Spec.NodeName))
		}
	}

	Expect(rejected).To(BeEmpty(),
		fmt.Sprintf("The NUMA-aware scheduler placed %d pod(s) where alignment was impossible: %s",
			len(rejected), strings.Join(rejected, ", ")))
}

// verifyPodNUMAAligned asserts every CPU the container was pinned to belongs to the same NUMA
// zone of the node it landed on.
func verifyPodNUMAAligned(nropPod *pod.Builder) {
	By(fmt.Sprintf("Asserting pod %q is NUMA aligned", nropPod.Definition.Name))

	// Only Guaranteed pods get exclusive CPUs, and only those can be NUMA aligned. A Burstable
	// pod shares the whole shared pool, so its cpuset spans every zone and would fail the check
	// below for a reason that has nothing to do with NROP.
	Expect(nropPod.Definition.Status.QOSClass).To(Equal(corev1.PodQOSGuaranteed),
		fmt.Sprintf("Pod %q has QoS class %q, NUMA alignment requires Guaranteed; "+
			"check the configured NROP workload resource requests and limits are equal integers",
			nropPod.Definition.Name, nropPod.Definition.Status.QOSClass))

	output, err := nropPod.ExecCommand([]string{"sh", "-c", cpusetCmd})
	Expect(err).ToNot(HaveOccurred(),
		fmt.Sprintf("Failed to read the cpuset of pod %q", nropPod.Definition.Name))

	podCPUs, err := parseCPUList(strings.TrimSpace(output.String()))
	Expect(err).ToNot(HaveOccurred(),
		fmt.Sprintf("Failed to parse the cpuset %q of pod %q", output.String(), nropPod.Definition.Name))
	Expect(podCPUs).ToNot(BeEmpty(),
		fmt.Sprintf("Pod %q reported an empty cpuset", nropPod.Definition.Name))

	zones := readNodeNUMAZones(nropPod)

	alignedZone := ""

	for zoneName, zoneCPUs := range zones {
		if isCPUSubset(podCPUs, zoneCPUs) {
			alignedZone = zoneName

			break
		}
	}

	zoneSummary := []string{}

	for zoneName, zoneCPUs := range zones {
		zoneSummary = append(zoneSummary, fmt.Sprintf("%s=[%s]", zoneName, formatCPUSet(zoneCPUs)))
	}

	sort.Strings(zoneSummary)

	Expect(alignedZone).ToNot(BeEmpty(),
		fmt.Sprintf("Pod %q on node %q is not NUMA aligned: CPUs [%s] span multiple zones (%s)",
			nropPod.Definition.Name, nropPod.Definition.Spec.NodeName,
			formatCPUSet(podCPUs), strings.Join(zoneSummary, " ")))

	klog.V(rdscoreparams.RDSCoreLogLevel).Infof("Pod %q on node %q is aligned on %s with CPUs [%s]",
		nropPod.Definition.Name, nropPod.Definition.Spec.NodeName, alignedZone, formatCPUSet(podCPUs))
}

// readNodeNUMAZones returns the CPUs of each NUMA zone of the node the pod is running on, keyed
// by zone name. sysfs is not namespaced, so the pod observes the node's real topology.
func readNodeNUMAZones(nropPod *pod.Builder) map[string][]int {
	output, err := nropPod.ExecCommand([]string{"sh", "-c", numaZonesCmd})
	Expect(err).ToNot(HaveOccurred(),
		fmt.Sprintf("Failed to read the NUMA topology of the node hosting pod %q",
			nropPod.Definition.Name))

	zones := map[string][]int{}

	for _, line := range strings.Split(output.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Each line is "/sys/devices/system/node/node0/cpulist:0-31,64-95".
		zonePath, cpuList, found := strings.Cut(line, ":")
		if !found {
			continue
		}

		zoneCPUs, err := parseCPUList(cpuList)
		Expect(err).ToNot(HaveOccurred(),
			fmt.Sprintf("Failed to parse the cpu list of %q", zonePath))

		zones[path.Base(path.Dir(zonePath))] = zoneCPUs
	}

	Expect(zones).ToNot(BeEmpty(),
		fmt.Sprintf("Found no NUMA zones on the node hosting pod %q", nropPod.Definition.Name))

	return zones
}

// isCPUSubset reports whether every CPU in subset is also in superset. An empty subset is not
// considered aligned.
func isCPUSubset(subset, superset []int) bool {
	if len(subset) == 0 {
		return false
	}

	inSuperset := make(map[int]bool, len(superset))
	for _, cpu := range superset {
		inSuperset[cpu] = true
	}

	for _, cpu := range subset {
		if !inSuperset[cpu] {
			return false
		}
	}

	return true
}

// formatCPUSet renders a CPU list as a sorted comma-separated string, for failure messages.
func formatCPUSet(cpus []int) string {
	sorted := make([]int, len(cpus))
	copy(sorted, cpus)
	sort.Ints(sorted)

	formatted := make([]string, 0, len(sorted))

	for _, cpu := range sorted {
		formatted = append(formatted, strconv.Itoa(cpu))
	}

	return strings.Join(formatted, ",")
}
