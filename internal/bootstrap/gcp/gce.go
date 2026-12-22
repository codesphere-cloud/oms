// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/codesphere-cloud/oms/internal/bootstrap/datacenter"
	"github.com/codesphere-cloud/oms/internal/github"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/node"
	"github.com/codesphere-cloud/oms/internal/util"
)

// VMDef describes a GCE VM to create during bootstrap, including its machine type, tags, disks and networking.
type VMDef struct {
	Name            string
	MachineType     string
	Tags            []string
	AdditionalDisks []int64
	OSDDeviceName   string
	// MinRootDiskSize raises the root disk to at least this size in GB, overriding a smaller
	// --root-disk-size. Zero keeps the configured size.
	MinRootDiskSize int64
	ExternalIP      bool
	// DataCenterID is the data center the VM belongs to, or 0 for the project-shared VMs
	// (jumpbox and postgres) that every data center uses.
	DataCenterID int
}

// Role returns the role whose host OS the VM boots. Like the VM type the bootstrap files its result
// under, it is decided by the first tag: Ceph for cephTag, k0s for all others.
func (v VMDef) Role() VMRole {
	if len(v.Tags) > 0 && v.Tags[0] == cephTag {
		return VMRoleCeph
	}

	return VMRoleK0s
}

// cephNodesPerDataCenter and k0sNodesPerDataCenter are the per-data-center node counts. Three
// Ceph nodes are the minimum for replication; three k0s nodes give one control plane and three
// workers, as written into the install config.
// jumpboxTag is the network tag of the jumpbox VM, which the air-gapped egress rules exempt, and
// cephTag the one of the Ceph VMs.
const (
	cephNodesPerDataCenter = 3
	k0sNodesPerDataCenter  = 3
	jumpboxTag             = "jumpbox"
	cephTag                = "ceph"
)

// localRegistryJumpboxRootDiskSize is the minimum root disk size in GB of the jumpbox of an
// installation using the local container registry. The jumpbox hosts that registry and the
// downloaded Codesphere package, which together fill the default 50 GB disk.
const localRegistryJumpboxRootDiskSize = 200

// sharedVMDefs returns the VMs that exist once per project, regardless of how many data centers
// are bootstrapped. The postgres node hosts the database both data centers share.
func sharedVMDefs(registryType RegistryType) []VMDef {
	jumpbox := VMDef{Name: "jumpbox", MachineType: "e2-medium", Tags: []string{jumpboxTag, "ssh"}, AdditionalDisks: []int64{}, ExternalIP: true}
	if registryType == RegistryTypeLocalContainer {
		jumpbox.MinRootDiskSize = localRegistryJumpboxRootDiskSize
	}

	return []VMDef{
		jumpbox,
		{Name: "postgres", MachineType: "e2-standard-2", Tags: []string{"postgres"}, AdditionalDisks: []int64{}, ExternalIP: true},
	}
}

// dataCenterVMDefs returns the Ceph and k0s VMs of one data center. The suffix is empty for the
// primary data center, so single-DC bootstraps keep the names ceph-1..3 and k0s-1..3.
func dataCenterVMDefs(dcID int, suffix string) []VMDef {
	defs := make([]VMDef, 0, cephNodesPerDataCenter+k0sNodesPerDataCenter)
	for i := 1; i <= cephNodesPerDataCenter; i++ {
		defs = append(defs, VMDef{
			Name:            fmt.Sprintf("ceph-%d%s", i, suffix),
			MachineType:     "e2-standard-8",
			Tags:            []string{cephTag},
			AdditionalDisks: []int64{10, 100},
			DataCenterID:    dcID,
		})
	}

	for i := 1; i <= k0sNodesPerDataCenter; i++ {
		defs = append(defs, VMDef{
			Name:            fmt.Sprintf("k0s-%d%s", i, suffix),
			MachineType:     "e2-standard-8",
			Tags:            []string{"k0s"},
			AdditionalDisks: []int64{},
			DataCenterID:    dcID,
		})
	}

	return defs
}

// VMDefsForEnv returns every VM definition of the environment: the project-shared VMs plus the
// Ceph and k0s VMs of each data center. When the environment carries no data centers — as with
// an infra file written before multi-DC support — it falls back to a single unsuffixed one.
func VMDefsForEnv(env *CodesphereEnvironment) []VMDef {
	if env.SingleVM {
		return []VMDef{SingleVMDef(env.MachineType)}
	}

	defs := sharedVMDefs(env.RegistryType)
	inCluster := env.DeploymentMode == files.DeploymentInCluster

	if inCluster {
		defs = defs[:1] // jumpbox
	}

	dcs := env.DataCenters
	if len(dcs) == 0 {
		dcs = []*datacenter.DataCenter{{ID: datacenter.PrimaryID}}
	}

	for _, dc := range dcs {
		nodes := dataCenterVMDefs(dc.ID, dc.Suffix)
		if inCluster {
			nodes = nodes[cephNodesPerDataCenter:]
			for i := range nodes {
				nodes[i].AdditionalDisks = []int64{200}
				nodes[i].OSDDeviceName = rookOSDDeviceName
			}
		}

		defs = append(defs, nodes...)
	}

	if env.MachineType != "" {
		for i := range defs {
			defs[i].MachineType = env.MachineType
		}
	}

	return defs
}

// SingleVMDef describes the all-in-one test host. The extra disk is reserved for Rook/Ceph.
func SingleVMDef(machineType string) VMDef {
	if machineType == "" {
		machineType = "e2-standard-8"
	}

	return VMDef{Name: "codesphere", MachineType: machineType, Tags: []string{"ssh", "k0s"}, AdditionalDisks: []int64{100}, ExternalIP: true}
}

// EnsureSingleVM provisions only the all-in-one host, using the same instance lifecycle and
// Spot capacity fallback as the regular GCP bootstrap.
func (b *Bootstrapper) EnsureSingleVM() error {
	sshKeys, err := b.getSSHKeys()
	if err != nil {
		return fmt.Errorf("failed to determine SSH keys: %w", err)
	}

	logs := make(chan string, 1)
	result, err := b.ensureVM(SingleVMDef(b.Env.MachineType), b.Env.RootDiskSize, sshKeys, logs)
	close(logs)

	for message := range logs {
		b.stlog.Logf("%s", message)
	}

	if err != nil {
		return err
	}

	b.Env.Jumpbox = &node.Node{NodeClient: b.NodeClient, FileIO: b.fw, KeyPath: util.ExpandPath(b.Env.SSHPrivateKeyPath)}
	b.Env.Jumpbox.UpdateNode(result.name, result.externalIP, result.internalIP)

	return nil
}

// validateVMProvisioningOptions checks that spot and preemptible options are not both set and
// that the host OS selections are supported, and records the host OS of every role.
func (b *Bootstrapper) validateVMProvisioningOptions() error {
	if b.Env.SpotVMs && b.Env.Preemptible {
		return fmt.Errorf("cannot specify both --spot-vms and --preemptible flags; use --spot-vms for the newer spot VM model")
	}

	return b.Env.ResolveHostOSes()
}

type vmResult struct {
	vmType     string // jumpbox, postgres, ceph, k0s
	name       string
	externalIP string
	internalIP string
	dcID       int
}

// EnsureComputeInstances ensures that all required compute instances are present and running.
func (b *Bootstrapper) EnsureComputeInstances() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	sshKeys, err := b.getSSHKeys()
	if err != nil {
		return fmt.Errorf("failed to determine SSH keys: %w", err)
	}

	vms := VMDefsForEnv(b.Env)

	wg := sync.WaitGroup{}
	errCh := make(chan error, len(vms))
	resultCh := make(chan vmResult, len(vms))
	// Creating a VM logs at most a raised root disk and a Spot fallback message.
	logCh := make(chan string, 2*len(vms))

	for _, vm := range vms {
		wg.Add(1)
		go func(vm VMDef) {
			defer wg.Done()

			result, err := b.ensureVM(vm, b.Env.RootDiskSize, sshKeys, logCh)
			if err != nil {
				errCh <- err
				return
			}

			resultCh <- result
		}(vm)
	}

	wg.Wait()

	close(errCh)
	close(resultCh)
	close(logCh)

	for msg := range logCh {
		b.stlog.Logf("%s", msg)
	}

	var errs []error
	for err := range errCh {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return fmt.Errorf("error ensuring compute instances: %w", errors.Join(errs...))
	}

	// Create nodes from results (in main goroutine, not in spawned goroutines)
	b.Env.Jumpbox = &node.Node{
		NodeClient: b.NodeClient,
		FileIO:     b.fw,
		KeyPath:    util.ExpandPath(b.Env.SSHPrivateKeyPath),
	}
	b.Env.PostgreSQLNode = nil
	dcByID := map[int]*datacenter.DataCenter{}

	for _, dc := range b.Env.DataCenters {
		dc.CephNodes = nil
		dc.ControlPlaneNodes = nil
		dcByID[dc.ID] = dc
	}

	for result := range resultCh {
		switch result.vmType {
		case "jumpbox":
			b.Env.Jumpbox.UpdateNode(result.name, result.externalIP, result.internalIP)
		case "postgres":
			b.Env.PostgreSQLNode = b.Env.Jumpbox.CreateSubNode(result.name, result.externalIP, result.internalIP)
		case cephTag:
			dc, ok := dcByID[result.dcID]
			if !ok {
				return fmt.Errorf("instance %s belongs to unknown data center %d", result.name, result.dcID)
			}

			dc.CephNodes = append(dc.CephNodes, b.Env.Jumpbox.CreateSubNode(result.name, result.externalIP, result.internalIP))
		case "k0s":
			dc, ok := dcByID[result.dcID]
			if !ok {
				return fmt.Errorf("instance %s belongs to unknown data center %d", result.name, result.dcID)
			}

			dc.ControlPlaneNodes = append(dc.ControlPlaneNodes, b.Env.Jumpbox.CreateSubNode(result.name, result.externalIP, result.internalIP))
		}
	}

	// Sort each data center's nodes by name to ensure consistent ordering, since the install
	// config assigns roles by index.
	for _, dc := range b.Env.DataCenters {
		sort.Slice(dc.CephNodes, func(i, j int) bool {
			return dc.CephNodes[i].GetName() < dc.CephNodes[j].GetName()
		})
		sort.Slice(dc.ControlPlaneNodes, func(i, j int) bool {
			return dc.ControlPlaneNodes[i].GetName() < dc.ControlPlaneNodes[j].GetName()
		})
	}

	return nil
}

func (b *Bootstrapper) getSSHKeys() (string, error) {
	sshKeys := ""

	if b.Env.GitHubPAT != "" && b.Env.GitHubTeamOrg != "" && b.Env.GitHubTeamSlug != "" {
		var err error

		sshKeys, err = github.GetSSHKeysFromGitHubTeam(b.ctx, b.GitHubClient, b.Env.GitHubTeamOrg, b.Env.GitHubTeamSlug)
		if err != nil {
			return "", fmt.Errorf("failed to get SSH keys from GitHub team: %w", err)
		}
	}

	pubKey, err := b.ReadSSHKey(b.Env.SSHPublicKeyPath)
	if err != nil {
		return "", fmt.Errorf("failed to read SSH public key: %w", err)
	}

	sshKeys += fmt.Sprintf("root:%s\nubuntu:%s", pubKey+"root", pubKey+"ubuntu")

	return sshKeys, nil
}

// ensureVM handles the full lifecycle of a single VM: check existence, restart if stopped,
// or create a new instance with spot fallback. Returns the VM result with assigned IPs.
func (b *Bootstrapper) ensureVM(vm VMDef, rootDiskSize int64, sshKeys string, logCh chan<- string) (vmResult, error) {
	projectID := b.Env.ProjectID
	zone := b.Env.Zone

	existingInstance, err := b.GCPClient.GetInstance(projectID, zone, vm.Name)
	if err != nil && !IsNotFoundError(err) {
		return vmResult{}, fmt.Errorf("failed to get instance %s: %w", vm.Name, err)
	}

	if existingInstance != nil {
		if err := b.checkReusedVMDistribution(vm, existingInstance); err != nil {
			return vmResult{}, err
		}

		switch s := existingInstance.GetStatus(); s {
		case "TERMINATED", "STOPPED":
			if err := b.GCPClient.StartInstance(projectID, zone, vm.Name); err != nil {
				return vmResult{}, fmt.Errorf("failed to start stopped instance %s: %w", vm.Name, err)
			}
		case "SUSPENDED":
			return vmResult{}, fmt.Errorf("instance %s is SUSPENDED; manual resume is required", vm.Name)
		}
	} else if err := b.createVM(vm, rootDiskSize, sshKeys, logCh); err != nil {
		return vmResult{}, err
	}

	readyInstance, err := b.waitForInstanceRunning(projectID, zone, vm.Name, vm.ExternalIP)
	if err != nil {
		return vmResult{}, fmt.Errorf("instance %s did not become ready: %w", vm.Name, err)
	}

	internalIP, externalIP := ExtractInstanceIPs(readyInstance)

	return vmResult{
		vmType:     vm.Tags[0],
		name:       vm.Name,
		externalIP: externalIP,
		internalIP: internalIP,
		dcID:       vm.DataCenterID,
	}, nil
}

// checkReusedVMDistribution refuses to reuse a VM whose boot disk comes from another distribution
// than the host OS its role resolves to: the host setup would run the wrong package manager and
// trust store on it. GCE licenses the boot disk under the image's project (ubuntu-os-cloud,
// rhel-cloud), so that project identifies the distribution; a disk without a known license passes.
func (b *Bootstrapper) checkReusedVMDistribution(vm VMDef, instance *computepb.Instance) error {
	wantOS := b.Env.HostOSFor(vm.Role())
	want := hostOSes[wantOS].distribution

	for _, disk := range instance.GetDisks() {
		if !disk.GetBoot() {
			continue
		}

		for _, license := range disk.GetLicenses() {
			if got := licenseDistribution(license); got != "" && got != want {
				return fmt.Errorf("instance %s already exists with a %s boot disk, but its role resolves to %s: "+
					"rerun with the host OS flags of the first run, or delete the project", vm.Name, got, wantOS)
			}
		}
	}

	return nil
}

// licenseDistribution returns the distribution of the host OS whose image project issued the
// license, or "" for a license of another project.
func licenseDistribution(license string) string {
	project := imageProject(license)
	for _, settings := range hostOSes {
		if imageProject(settings.sourceImage) == project {
			return settings.distribution
		}
	}

	return ""
}

// imageProject returns the project of an image or license path such as
// "https://www.googleapis.com/compute/v1/projects/ubuntu-os-cloud/global/licenses/ubuntu-2204-lts".
func imageProject(path string) string {
	_, rest, ok := strings.Cut(path, "projects/")
	if !ok {
		return ""
	}

	project, _, _ := strings.Cut(rest, "/")

	return project
}

// createVM creates a new instance for the VM. A VM with a minimum root disk size gets at least that
// size, which is only reported here so runs that find the VM already existing stay quiet.
func (b *Bootstrapper) createVM(vm VMDef, rootDiskSize int64, sshKeys string, logCh chan<- string) error {
	if vm.MinRootDiskSize > rootDiskSize {
		logCh <- fmt.Sprintf("Increasing the root disk of %s from %d GB to the minimum of %d GB", vm.Name, rootDiskSize, vm.MinRootDiskSize)

		rootDiskSize = vm.MinRootDiskSize
	}

	instance, err := b.buildInstanceSpec(vm, rootDiskSize, sshKeys)
	if err != nil {
		return err
	}

	return b.CreateInstanceWithFallback(b.Env.ProjectID, b.Env.Zone, instance, vm.Name, logCh)
}

// buildInstanceSpec constructs the full compute instance specification for a VM.
func (b *Bootstrapper) buildInstanceSpec(vm VMDef, rootDiskSize int64, sshKeys string) (*computepb.Instance, error) {
	projectID := b.Env.ProjectID
	region := b.Env.Region
	zone := b.Env.Zone

	network := fmt.Sprintf("projects/%s/global/networks/%s-vpc", projectID, projectID)
	subnetwork := fmt.Sprintf("projects/%s/regions/%s/subnetworks/%s-%s-subnet", projectID, region, projectID, region)
	diskType := fmt.Sprintf("projects/%s/zones/%s/diskTypes/pd-ssd", projectID, zone)

	sourceImage, err := b.Env.HostOSFor(vm.Role()).SourceImage()
	if err != nil {
		return nil, fmt.Errorf("failed to get the source image for %s: %w", vm.Name, err)
	}

	disks := []*computepb.AttachedDisk{
		{
			Boot:       protoBool(true),
			AutoDelete: protoBool(true),
			Type:       protoString("PERSISTENT"),
			InitializeParams: &computepb.AttachedDiskInitializeParams{
				DiskType:    &diskType,
				DiskSizeGb:  protoInt64(rootDiskSize),
				SourceImage: &sourceImage,
			},
		},
	}
	for _, diskSize := range vm.AdditionalDisks {
		disk := &computepb.AttachedDisk{
			Boot:       protoBool(false),
			AutoDelete: protoBool(true),
			Type:       protoString("PERSISTENT"),
			InitializeParams: &computepb.AttachedDiskInitializeParams{
				DiskSizeGb: protoInt64(diskSize),
				DiskType:   &diskType,
			},
		}
		if vm.OSDDeviceName != "" {
			disk.DeviceName = protoString(vm.OSDDeviceName)
		}

		disks = append(disks, disk)
	}

	serviceAccount := fmt.Sprintf("cloud-controller@%s.iam.gserviceaccount.com", projectID)
	instance := &computepb.Instance{
		Name: protoString(vm.Name),
		ServiceAccounts: []*computepb.ServiceAccount{
			{
				Email:  protoString(serviceAccount),
				Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
			},
		},
		MachineType: protoString(fmt.Sprintf("zones/%s/machineTypes/%s", zone, vm.MachineType)),
		Tags: &computepb.Tags{
			Items: vm.Tags,
		},
		Scheduling: b.BuildSchedulingConfig(),
		NetworkInterfaces: []*computepb.NetworkInterface{
			{
				Network:    protoString(network),
				Subnetwork: protoString(subnetwork),
			},
		},
		Disks: disks,
		Metadata: &computepb.Metadata{
			Items: []*computepb.Items{
				{
					Key:   protoString("ssh-keys"),
					Value: protoString(sshKeys),
				},
			},
		},
	}

	if vm.ExternalIP {
		instance.NetworkInterfaces[0].AccessConfigs = []*computepb.AccessConfig{
			{
				Name: protoString("External NAT"),
				Type: protoString("ONE_TO_ONE_NAT"),
			},
		}
	}

	return instance, nil
}

// ExtractInstanceIPs returns the internal and external IPs from a compute instance.
func ExtractInstanceIPs(inst *computepb.Instance) (internalIP, externalIP string) {
	if len(inst.GetNetworkInterfaces()) > 0 {
		internalIP = inst.GetNetworkInterfaces()[0].GetNetworkIP()
		if len(inst.GetNetworkInterfaces()[0].GetAccessConfigs()) > 0 {
			externalIP = inst.GetNetworkInterfaces()[0].GetAccessConfigs()[0].GetNatIP()
		}
	}

	return
}

// IsInstanceReady checks if an instance is RUNNING with its internal IP assigned,
// and optionally its external IP as well.
func IsInstanceReady(inst *computepb.Instance, needsExternalIP bool) bool {
	if inst.GetStatus() != "RUNNING" || len(inst.GetNetworkInterfaces()) == 0 {
		return false
	}

	ni := inst.GetNetworkInterfaces()[0]
	if ni.GetNetworkIP() == "" {
		return false
	}

	if needsExternalIP && (len(ni.GetAccessConfigs()) == 0 || ni.GetAccessConfigs()[0].GetNatIP() == "") {
		return false
	}

	return true
}

// BuildSchedulingConfig creates the scheduling configuration based on spot/preemptible settings
func (b *Bootstrapper) BuildSchedulingConfig() *computepb.Scheduling {
	if b.Env.SpotVMs {
		return &computepb.Scheduling{
			ProvisioningModel:         protoString("SPOT"),
			OnHostMaintenance:         protoString("TERMINATE"),
			AutomaticRestart:          protoBool(false),
			InstanceTerminationAction: protoString("STOP"),
		}
	}

	if b.Env.Preemptible {
		return &computepb.Scheduling{
			Preemptible: protoBool(true),
		}
	}

	return &computepb.Scheduling{}
}

// CreateInstanceWithFallback attempts to create an instance with the configured settings.
// If spot VMs are enabled and creation fails due to capacity issues, it falls back to standard VMs.
func (b *Bootstrapper) CreateInstanceWithFallback(projectID, zone string, instance *computepb.Instance, vmName string, logCh chan<- string) error {
	err := b.GCPClient.CreateInstance(projectID, zone, instance)
	if err == nil {
		return nil
	}

	if IsAlreadyExistsError(err) {
		return nil
	}

	if b.Env.SpotVMs && !b.Env.SpotOnly && IsSpotCapacityError(err) {
		logCh <- fmt.Sprintf("Spot capacity unavailable for %s, falling back to standard VM", vmName)

		instance.Scheduling = &computepb.Scheduling{}

		err = b.GCPClient.CreateInstance(projectID, zone, instance)
		if err != nil && !IsAlreadyExistsError(err) {
			return fmt.Errorf("failed to create instance %s (fallback to standard VM): %w", vmName, err)
		}

		return nil
	}

	return fmt.Errorf("failed to create instance %s: %w", vmName, err)
}

// waitForInstanceRunning polls GetInstance until the instance status is RUNNING
// and its internal IP (and external IP, when needsExternalIP is true) are populated.
// It returns the ready instance or an error if the deadline is exceeded.
func (b *Bootstrapper) waitForInstanceRunning(projectID, zone, name string, needsExternalIP bool) (*computepb.Instance, error) {
	const (
		maxAttempts  = 60
		pollInterval = 5 * time.Second
	)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		inst, err := b.GCPClient.GetInstance(projectID, zone, name)
		if err != nil {
			if IsNotFoundError(err) {
				if attempt < maxAttempts-1 {
					b.Time.Sleep(pollInterval)
				}

				continue
			}

			return nil, fmt.Errorf("failed to poll instance %s: %w", name, err)
		}

		if IsInstanceReady(inst, needsExternalIP) {
			return inst, nil
		}

		if attempt < maxAttempts-1 {
			b.Time.Sleep(pollInterval)
		}
	}

	return nil, fmt.Errorf("timed out waiting for instance %s to be RUNNING with IPs assigned after %s",
		name, pollInterval*time.Duration(maxAttempts))
}

// findVMDef looks up a VM definition by name among the given definitions. Returns nil if not
// found.
func findVMDef(defs []VMDef, name string) *VMDef {
	for i := range defs {
		if defs[i].Name == name {
			return &defs[i]
		}
	}

	return nil
}

// validVMNames returns the names of the given VM definitions.
func validVMNames(defs []VMDef) []string {
	names := make([]string, len(defs))
	for i, vm := range defs {
		names[i] = vm.Name
	}

	return names
}

// RestartVM restarts a single stopped or terminated VM by a name defined for this environment.
func (b *Bootstrapper) RestartVM(name string) error {
	defs := VMDefsForEnv(b.Env)

	vm := findVMDef(defs, name)
	if vm == nil {
		return fmt.Errorf("unknown VM name %q; valid names are: %s", name, strings.Join(validVMNames(defs), ", "))
	}

	projectID := b.Env.ProjectID
	zone := b.Env.Zone

	inst, err := b.GCPClient.GetInstance(projectID, zone, name)
	if err != nil {
		if IsNotFoundError(err) {
			return fmt.Errorf("instance %s does not exist in project %s / zone %s; did you run bootstrap first?", name, projectID, zone)
		}

		return fmt.Errorf("failed to get instance %s: %w", name, err)
	}

	switch s := inst.GetStatus(); s {
	case "RUNNING":
		log.Printf("Instance %s is already running", name)
		return nil
	case "TERMINATED", "STOPPED":
		log.Printf("Starting stopped instance %s...", name)

		if err := b.GCPClient.StartInstance(projectID, zone, name); err != nil {
			return fmt.Errorf("failed to start instance %s: %w", name, err)
		}
	case "SUSPENDED":
		return fmt.Errorf("instance %s is SUSPENDED; manual resume is required", name)
	default:
		return fmt.Errorf("instance %s is in unexpected state %q", name, s)
	}

	readyInstance, err := b.waitForInstanceRunning(projectID, zone, name, vm.ExternalIP)
	if err != nil {
		return fmt.Errorf("instance %s did not become ready: %w", name, err)
	}

	internalIP, externalIP := ExtractInstanceIPs(readyInstance)
	log.Printf("Instance %s is now running (internal=%s, external=%s)", name, internalIP, externalIP)

	return nil
}

// RestartVMs restarts all stopped or terminated VMs of the environment, across every data center.
func (b *Bootstrapper) RestartVMs() error {
	var errs []error

	for _, vm := range VMDefsForEnv(b.Env) {
		if err := b.RestartVM(vm.Name); err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("errors restarting VMs: %w", errors.Join(errs...))
	}

	return nil
}

// ReadSSHKey reads an SSH key file, expanding ~ in the path
func (b *Bootstrapper) ReadSSHKey(path string) (string, error) {
	realPath := util.ExpandPath(path)

	data, err := b.fw.ReadFile(realPath)
	if err != nil {
		return "", fmt.Errorf("error reading SSH key from %s: %w", realPath, err)
	}

	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", fmt.Errorf("SSH key at %s is empty", realPath)
	}

	return key, nil
}

// GetNodeByName returns the node by the given name
// Returns an error if gce instance is not found
func (b *Bootstrapper) GetNodeByName(name string) (*node.Node, error) {
	existingInstance, err := b.GCPClient.GetInstance(b.Env.ProjectID, b.Env.Zone, name)
	if err != nil {
		return nil, fmt.Errorf("failed to get instance %s: %w", name, err)
	}

	existingNode := &node.Node{
		NodeClient: b.NodeClient,
		FileIO:     b.fw,
		KeyPath:    util.ExpandPath(b.Env.SSHPrivateKeyPath),
	}

	internalIP, externalIP := ExtractInstanceIPs(existingInstance)
	existingNode.UpdateNode(name, externalIP, internalIP)

	return existingNode, nil
}
