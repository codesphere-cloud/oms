// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"slices"

	artifact "cloud.google.com/go/artifactregistry/apiv1"
	artifactpb "cloud.google.com/go/artifactregistry/apiv1/artifactregistrypb"
	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"cloud.google.com/go/iam/apiv1/iampb"
	resourcemanager "cloud.google.com/go/resourcemanager/apiv3"
	"cloud.google.com/go/resourcemanager/apiv3/resourcemanagerpb"
	serviceusage "cloud.google.com/go/serviceusage/apiv1"
	"cloud.google.com/go/serviceusage/apiv1/serviceusagepb"
	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/util"
	"github.com/lithammer/shortuuid"
	"google.golang.org/api/cloudbilling/v1"
	"google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iam/v1"
	"google.golang.org/api/iterator"
	publicca "google.golang.org/api/publicca/v1"
	storage "google.golang.org/api/storage/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// ClientManager is the interface for high-level GCP operations.
//
//mockery:generate: true
type ClientManager interface {
	GetProjectByName(folderID string, displayName string) (*resourcemanagerpb.Project, error)
	CreateProjectID(projectName string) string
	CreateProject(parent, projectName, displayName string, labels map[string]string) (string, error)
	UpdateProject(projectID string, labels map[string]string) error
	DeleteProject(projectID string) error
	IsOMSManagedProject(projectID string) (bool, error)
	GetBillingInfo(projectID string) (*cloudbilling.ProjectBillingInfo, error)
	EnableBilling(projectID, billingAccount string) error
	EnableAPIs(projectID string, apis []string) error
	GetArtifactRegistry(projectID, region, repoName string) (*artifactpb.Repository, error)
	CreateArtifactRegistry(projectID, region, repoName string) (*artifactpb.Repository, error)
	CreateServiceAccount(projectID, name, displayName string) (string, bool, error)
	CreateServiceAccountKey(projectID, saEmail string) (string, error)
	AssignIAMRole(projectID, saEmail string, saProjectID string, roles []string) error
	RemoveIAMRoleBinding(projectID, saName string, saProjectID string, roles []string) error
	CreateVPC(projectID, region, networkName, subnetName, routerName, natName string) error
	EnsurePrivateGoogleAccess(projectID, region, networkName, subnetName string) error
	CreateFirewallRule(projectID string, rule *computepb.Firewall) error
	DeleteFirewallRule(projectID, ruleName string) error
	CreateInstance(projectID, zone string, instance *computepb.Instance) error
	GetInstance(projectID, zone, instanceName string) (*computepb.Instance, error)
	StartInstance(projectID, zone, instanceName string) error
	CreateAddress(projectID, region string, address *computepb.Address) (string, error)
	GetAddress(projectID, region, addressName string) (*computepb.Address, error)
	EnsureDNSManagedZone(projectID, zoneName, dnsName, description string) error
	EnsureDNSRecordSets(projectID, zoneName string, records []*dns.ResourceRecordSet) error
	DeleteDNSRecordSets(projectID, zoneName string, records []DNSRecordName) error
	CreatePublicCAExternalAccountKey(projectID string) (keyID, b64MacKey string, err error)
	EnsureStorageBucket(projectID, bucketName, location string) error
	CreateHMACKey(projectID, serviceAccountEmail string) (accessID, secret string, err error)
}

// Client is the production implementation of ClientManager backed by the GCP SDKs.
type Client struct {
	ctx             context.Context
	st              *bootstrap.StepLogger
	CredentialsFile string
}

// NewClient creates a GCP client that uses the given context and step logger.
func NewClient(ctx context.Context, st *bootstrap.StepLogger, credentialsFile string) *Client {
	return &Client{
		ctx:             ctx,
		st:              st,
		CredentialsFile: credentialsFile,
	}
}

// GetProjectByName retrieves a GCP project by its display name within the specified folder.
func (c *Client) GetProjectByName(folderID string, displayName string) (*resourcemanagerpb.Project, error) {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	req := &resourcemanagerpb.ListProjectsRequest{
		Parent:      fmt.Sprintf("folders/%s", folderID),
		ShowDeleted: false,
	}

	it := client.ListProjects(c.ctx, req)

	for {
		project, err := it.Next()
		if err == iterator.Done {
			// No more results found
			return nil, fmt.Errorf("project not found: %s", displayName)
		}

		if err != nil {
			return nil, fmt.Errorf("error iterating projects: %w", err)
		}

		// Because the filter is a prefix search on the display name,
		// we should perform an exact match check here to be sure.
		if project.GetDisplayName() == displayName {
			return project, nil
		}
	}
}

// CreateProjectID generates a unique project ID based on the given project name.
func (c *Client) CreateProjectID(projectName string) string {
	projectGUID := strings.ToLower(shortuuid.New()[:8])
	return projectName + "-" + projectGUID
}

// CreateProject creates a new GCP project under the specified parent (folder or organization).
// It returns the project ID of the newly created project.
func (c *Client) CreateProject(parent, projectID, displayName string, labels map[string]string) (string, error) {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return "", fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	project := &resourcemanagerpb.Project{
		ProjectId:   projectID,
		DisplayName: displayName,
		Parent:      parent,
		Labels:      labels,
	}

	op, err := client.CreateProject(c.ctx, &resourcemanagerpb.CreateProjectRequest{Project: project})
	if err != nil {
		return "", fmt.Errorf("failed to create project %s with config %v: %w", projectID, project, err)
	}

	resp, err := op.Wait(c.ctx)
	if err != nil {
		return "", fmt.Errorf("failed to wait for project creation: %w", err)
	}

	return resp.ProjectId, nil
}

// UpdateProject updates the project's labels of an existing GCP project.
// Returns an error if the update operation fails or if the project does not exist.
func (c *Client) UpdateProject(projectID string, labels map[string]string) error {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	project := &resourcemanagerpb.Project{
		Name:   getProjectResourceName(projectID),
		Labels: labels,
	}

	op, err := client.UpdateProject(c.ctx, &resourcemanagerpb.UpdateProjectRequest{
		Project: project,
		UpdateMask: &fieldmaskpb.FieldMask{
			Paths: []string{"labels"},
		},
	})
	if err != nil {
		return fmt.Errorf("failed to update project %s with config %v: %w", projectID, project, err)
	}

	if _, err = op.Wait(c.ctx); err != nil {
		return fmt.Errorf("failed to wait for project update: %w", err)
	}

	return nil
}

// DeleteProject deletes the specified GCP project.
func (c *Client) DeleteProject(projectID string) error {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	op, err := client.DeleteProject(c.ctx, &resourcemanagerpb.DeleteProjectRequest{
		Name: getProjectResourceName(projectID),
	})
	if err != nil {
		return fmt.Errorf("failed to initiate project deletion: %w", err)
	}

	if _, err = op.Wait(c.ctx); err != nil {
		return fmt.Errorf("failed to wait for project deletion: %w", err)
	}

	return nil
}

// IsOMSManagedProject checks if the given project was created by OMS by verifying the 'oms-managed' label.
func (c *Client) IsOMSManagedProject(projectID string) (bool, error) {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return false, fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	project, err := client.GetProject(c.ctx, &resourcemanagerpb.GetProjectRequest{
		Name: getProjectResourceName(projectID),
	})
	if err != nil {
		return false, fmt.Errorf("failed to get project: %w", err)
	}

	return CheckOMSManagedLabel(project.Labels), nil
}

func getProjectResourceName(projectID string) string {
	return fmt.Sprintf("projects/%s", projectID)
}

func getBillingAccountResourceName(billingAccount string) string {
	return fmt.Sprintf("billingAccounts/%s", billingAccount)
}

// GetBillingInfo retrieves the billing information for the given project.
func (c *Client) GetBillingInfo(projectID string) (*cloudbilling.ProjectBillingInfo, error) {
	billingService, err := cloudbilling.NewService(c.ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create billing service: %w", err)
	}

	projectName := getProjectResourceName(projectID)

	billingInfo, err := billingService.Projects.GetBillingInfo(projectName).Context(c.ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("failed to get billing info for project %s: %w", projectID, err)
	}

	return billingInfo, nil
}

// EnableBilling enables billing for the given project using the specified billing account.
func (c *Client) EnableBilling(projectID, billingAccount string) error {
	billingService, err := cloudbilling.NewService(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create billing service: %w", err)
	}

	projectName := getProjectResourceName(projectID)
	billingInfo := &cloudbilling.ProjectBillingInfo{
		BillingAccountName: getBillingAccountResourceName(billingAccount),
	}

	_, err = billingService.Projects.UpdateBillingInfo(projectName, billingInfo).Context(c.ctx).Do()
	if err != nil {
		return fmt.Errorf("failed to update billing info for project %s: %w", projectID, err)
	}

	return nil
}

// EnableAPIs enables the specified APIs for the given project.
func (c *Client) EnableAPIs(projectID string, apis []string) error {
	client, err := serviceusage.NewClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create service usage client: %w", err)
	}
	defer util.IgnoreError(client.Close)
	// enable APIs in parallel
	wg := sync.WaitGroup{}

	errCh := make(chan error, len(apis))
	for _, api := range apis {
		serviceName := fmt.Sprintf("projects/%s/services/%s", projectID, api)

		wg.Add(1)

		go func(serviceName, api string) {
			defer wg.Done()

			c.st.Logf("Enabling API %s", api)

			op, err := client.EnableService(c.ctx, &serviceusagepb.EnableServiceRequest{Name: serviceName})
			if status.Code(err) == codes.AlreadyExists {
				c.st.Logf("API %s already enabled", api)
				return
			}

			if err != nil {
				errCh <- fmt.Errorf("failed to enable API %s: %w", api, err)
				return
			}

			if _, err := op.Wait(c.ctx); err != nil {
				errCh <- fmt.Errorf("failed to enable API %s: %w", api, err)
				return
			}

			c.st.Logf("API %s enabled", api)
		}(serviceName, api)
	}

	wg.Wait()
	close(errCh)

	errStr := ""
	for err := range errCh {
		errStr += err.Error() + "; "
	}

	if len(errStr) > 0 {
		return fmt.Errorf("errors occurred while enabling APIs: %s", errStr)
	}

	return nil
}

// CreateArtifactRegistry creates and returns an Artifact Registry repository by its name.
func (c *Client) CreateArtifactRegistry(projectID, region, repoName string) (*artifactpb.Repository, error) {
	client, err := artifact.NewClient(c.ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create artifact registry client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	parent := fmt.Sprintf("projects/%s/locations/%s", projectID, region)
	repoReq := &artifactpb.CreateRepositoryRequest{
		Parent:       parent,
		RepositoryId: repoName,
		Repository: &artifactpb.Repository{
			Format:      artifactpb.Repository_DOCKER,
			Description: "Codesphere managed registry",
		},
	}

	op, err := client.CreateRepository(c.ctx, repoReq)
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return nil, fmt.Errorf("failed to create artifact registry repository %s: %w", repoName, err)
	}

	var repo *artifactpb.Repository

	if err == nil {
		_, err = op.Wait(c.ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to wait for artifact registry creation: %w", err)
		}
	}

	// get repo again to ensure all infos are stored, else e.g. uri would be missing
	repo, err = c.GetArtifactRegistry(projectID, region, repoName)
	if err != nil {
		return nil, fmt.Errorf("failed to get newly created artifact registry: %w", err)
	}

	return repo, nil
}

// GetArtifactRegistry retrieves an existing Artifact Registry repository by its name.
func (c *Client) GetArtifactRegistry(projectID, region, repoName string) (*artifactpb.Repository, error) {
	client, err := artifact.NewClient(c.ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create artifact registry client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	fullRepoName := fmt.Sprintf("projects/%s/locations/%s/repositories/%s", projectID, region, repoName)

	repo, err := client.GetRepository(c.ctx, &artifactpb.GetRepositoryRequest{
		Name: fullRepoName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get artifact registry repository: %w", err)
	}

	return repo, nil
}

// CreateServiceAccount creates a new service account with the given name and display name.
// It returns the email of the created service account, a boolean indicating whether the account was newly created,
// and an error if any occurred during the process.
func (c *Client) CreateServiceAccount(projectID, name, displayName string) (string, bool, error) {
	saMail := fmt.Sprintf("%s@%s.iam.gserviceaccount.com", name, projectID)

	iamService, err := iam.NewService(c.ctx)
	if err != nil {
		return saMail, false, fmt.Errorf("failed to create IAM service: %w", err)
	}

	saReq := &iam.CreateServiceAccountRequest{
		AccountId: name,
		ServiceAccount: &iam.ServiceAccount{
			DisplayName: displayName,
		},
	}

	_, err = iamService.Projects.ServiceAccounts.Create(fmt.Sprintf("projects/%s", projectID), saReq).Context(c.ctx).Do()
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return saMail, false, fmt.Errorf("failed to create service account %s: %w", name, err)
	}

	if err != nil && strings.Contains(err.Error(), "already exists") {
		return saMail, false, nil
	}

	return saMail, true, nil
}

// CreateServiceAccountKey creates a new key for the specified service account.
// It returns the private key data in PEM format and an error if any occurred during the process.
func (c *Client) CreateServiceAccountKey(projectID, saEmail string) (string, error) {
	iamService, err := iam.NewService(c.ctx)
	if err != nil {
		return "", fmt.Errorf("failed to create IAM service: %w", err)
	}

	keyReq := &iam.CreateServiceAccountKeyRequest{}
	saName := fmt.Sprintf("projects/%s/serviceAccounts/%s", projectID, saEmail)

	key, err := iamService.Projects.ServiceAccounts.Keys.Create(saName, keyReq).Context(c.ctx).Do()
	if err != nil {
		return "", fmt.Errorf("failed to create key for service account %s: %w", saEmail, err)
	}

	return string(key.PrivateKeyData), nil
}

// AssignIAMRole assigns the specified IAM role to a service account in a project.
func (c *Client) AssignIAMRole(projectID, saName string, saProjectID string, roles []string) error {
	saEmail := fmt.Sprintf("%s@%s.iam.gserviceaccount.com", saName, saProjectID)
	member := fmt.Sprintf("serviceAccount:%s", saEmail)
	resource := fmt.Sprintf("projects/%s", projectID)

	return c.addRoleBindingToProject(member, roles, resource)
}

func (c *Client) addRoleBindingToProject(member string, roles []string, resource string) error {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	getReq := &iampb.GetIamPolicyRequest{
		Resource: resource,
	}

	policy, err := client.GetIamPolicy(c.ctx, getReq)
	if err != nil {
		return fmt.Errorf("failed to get IAM policy for %s: %w", resource, err)
	}

	// Add role bindings to policy
	updated := false

	for _, role := range roles {
		bindingExists := false

		for _, binding := range policy.Bindings {
			if binding.Role == role {
				if !slices.Contains(binding.Members, member) {
					binding.Members = append(binding.Members, member)
					updated = true
				}

				bindingExists = true

				break
			}
		}

		if bindingExists {
			continue
		}

		// Assign role
		policy.Bindings = append(policy.Bindings, &iampb.Binding{
			Role:    role,
			Members: []string{member},
		})
		updated = true
	}

	if !updated {
		return nil
	}

	setReq := &iampb.SetIamPolicyRequest{
		Resource: resource,
		Policy:   policy,
	}
	if _, err = client.SetIamPolicy(c.ctx, setReq); err != nil {
		return fmt.Errorf("failed to set IAM policy for %s: %w", resource, err)
	}

	return nil
}

// RemoveIAMRoleBinding removes the specified IAM role bindings for a service account from a project.
func (c *Client) RemoveIAMRoleBinding(projectID, saName string, saProjectID string, roles []string) error {
	saEmail := fmt.Sprintf("%s@%s.iam.gserviceaccount.com", saName, saProjectID)
	member := fmt.Sprintf("serviceAccount:%s", saEmail)
	resource := fmt.Sprintf("projects/%s", projectID)

	return c.removeRoleBindingFromProject(member, roles, resource)
}

func (c *Client) removeRoleBindingFromProject(member string, roles []string, resource string) error {
	client, err := resourcemanager.NewProjectsClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create resource manager client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	policy, err := client.GetIamPolicy(c.ctx, &iampb.GetIamPolicyRequest{Resource: resource})
	if err != nil {
		return fmt.Errorf("failed to get IAM policy for %s: %w", resource, err)
	}

	updated := false

	for _, role := range roles {
		for i, binding := range policy.Bindings {
			if binding.Role != role {
				continue
			}

			before := len(binding.Members)

			policy.Bindings[i].Members = slices.DeleteFunc(binding.Members, func(m string) bool {
				return m == member
			})
			if len(policy.Bindings[i].Members) != before {
				updated = true
			}

			break
		}
	}

	if !updated {
		return nil
	}

	var validBindings []*iampb.Binding

	for _, b := range policy.Bindings {
		if len(b.Members) > 0 {
			validBindings = append(validBindings, b)
		}
	}

	policy.Bindings = validBindings

	_, err = client.SetIamPolicy(c.ctx, &iampb.SetIamPolicyRequest{
		Resource: resource,
		Policy:   policy,
	})
	if err != nil {
		return fmt.Errorf("failed to set IAM policy for %s: %w", resource, err)
	}

	return nil
}

// CreateVPC creates a VPC network with the specified subnet, router, and NAT gateway.
func (c *Client) CreateVPC(projectID, region, networkName, subnetName, routerName, natName string) error {
	// Create Network
	networksClient, err := compute.NewNetworksRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create networks client: %w", err)
	}
	defer util.IgnoreError(networksClient.Close)

	network := &computepb.Network{
		Name:                  &networkName,
		AutoCreateSubnetworks: protoBool(false),
	}

	op, err := networksClient.Insert(c.ctx, &computepb.InsertNetworkRequest{
		Project:         projectID,
		NetworkResource: network,
	})
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return fmt.Errorf("failed to create network %s: %w", networkName, err)
	}

	if err == nil {
		if err := op.Wait(c.ctx); err != nil {
			return fmt.Errorf("failed to wait for network creation: %w", err)
		}
	}

	c.st.Logf("Network %s ensured", networkName)

	// Create Subnet
	subnetsClient, err := compute.NewSubnetworksRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create subnetworks client: %w", err)
	}
	defer util.IgnoreError(subnetsClient.Close)

	subnet := &computepb.Subnetwork{
		Name:        &subnetName,
		IpCidrRange: protoString("10.10.0.0/20"),
		Region:      &region,
		Network:     protoString(fmt.Sprintf("projects/%s/global/networks/%s", projectID, networkName)),
	}

	op, err = subnetsClient.Insert(c.ctx, &computepb.InsertSubnetworkRequest{
		Project:            projectID,
		Region:             region,
		SubnetworkResource: subnet,
	})
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return fmt.Errorf("failed to create subnetwork %s: %w", subnetName, err)
	}

	if err == nil {
		if err := op.Wait(c.ctx); err != nil {
			return fmt.Errorf("failed to wait for subnetwork creation: %w", err)
		}
	}

	c.st.Logf("Subnetwork %s ensured", subnetName)

	// Create Router
	routersClient, err := compute.NewRoutersRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create routers client: %w", err)
	}
	defer util.IgnoreError(routersClient.Close)

	router := &computepb.Router{
		Name:    &routerName,
		Region:  &region,
		Network: protoString(fmt.Sprintf("projects/%s/global/networks/%s", projectID, networkName)),
	}

	op, err = routersClient.Insert(c.ctx, &computepb.InsertRouterRequest{
		Project:        projectID,
		Region:         region,
		RouterResource: router,
	})
	if err != nil && !IsAlreadyExistsError(err) {
		return fmt.Errorf("failed to create router: %w", err)
	}

	if err == nil {
		if err := op.Wait(c.ctx); err != nil {
			return fmt.Errorf("failed to wait for router creation: %w", err)
		}
	}

	c.st.Logf("Router %s ensured", routerName)

	// Create NAT Gateway
	natsClient, err := compute.NewRoutersRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create routers client for NAT: %w", err)
	}
	defer util.IgnoreError(natsClient.Close)

	nat := &computepb.RouterNat{
		Name:                          &natName,
		SourceSubnetworkIpRangesToNat: protoString("ALL_SUBNETWORKS_ALL_IP_RANGES"),
		NatIpAllocateOption:           protoString("AUTO_ONLY"),
		LogConfig: &computepb.RouterNatLogConfig{
			Enable: protoBool(false),
			Filter: protoString("ERRORS_ONLY"),
		},
	}
	// Patch NAT config to router
	_, err = routersClient.Patch(c.ctx, &computepb.PatchRouterRequest{
		Project: projectID,
		Region:  region,
		Router:  routerName,
		RouterResource: &computepb.Router{
			Name: &routerName,
			Nats: []*computepb.RouterNat{nat},
		},
	})
	if err != nil && !IsAlreadyExistsError(err) {
		return fmt.Errorf("failed to create NAT gateway: %w", err)
	}

	c.st.Logf("NAT gateway %s ensured", natName)

	return nil
}

// CreateFirewallRule creates a firewall rule in the specified project.
func (c *Client) CreateFirewallRule(projectID string, rule *computepb.Firewall) error {
	firewallsClient, err := compute.NewFirewallsRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create firewalls client: %w", err)
	}
	defer util.IgnoreError(firewallsClient.Close)

	_, err = firewallsClient.Insert(c.ctx, &computepb.InsertFirewallRequest{
		Project:          projectID,
		FirewallResource: rule,
	})
	if err != nil && !IsAlreadyExistsError(err) {
		return fmt.Errorf("failed to create firewall rule: %w", err)
	}

	return nil
}

// DeleteFirewallRule deletes the named firewall rule from the specified project. A rule that does
// not exist counts as deleted.
func (c *Client) DeleteFirewallRule(projectID, ruleName string) error {
	firewallsClient, err := compute.NewFirewallsRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create firewalls client: %w", err)
	}
	defer util.IgnoreError(firewallsClient.Close)

	op, err := firewallsClient.Delete(c.ctx, &computepb.DeleteFirewallRequest{
		Project:  projectID,
		Firewall: ruleName,
	})
	if IsNotFoundError(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to send delete request: %w", err)
	}

	if err := op.Wait(c.ctx); err != nil {
		return fmt.Errorf("failed to wait for deletion: %w", err)
	}

	return nil
}

// CreateInstance creates a new Compute Engine instance in the specified project and zone.
func (c *Client) CreateInstance(projectID, zone string, instance *computepb.Instance) error {
	client, err := compute.NewInstancesRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create instances client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	op, err := client.Insert(c.ctx, &computepb.InsertInstanceRequest{
		Project:          projectID,
		Zone:             zone,
		InstanceResource: instance,
	})
	if err != nil {
		return fmt.Errorf("failed to create instance: %w", err)
	}

	if err := op.Wait(c.ctx); err != nil {
		return fmt.Errorf("failed to wait for instance creation: %w", err)
	}

	return nil
}

// GetInstance retrieves a Compute Engine instance by its name in the specified project and zone.
func (c *Client) GetInstance(projectID, zone, instanceName string) (*computepb.Instance, error) {
	client, err := compute.NewInstancesRESTClient(c.ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create instances client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	instance, err := client.Get(c.ctx, &computepb.GetInstanceRequest{
		Project:  projectID,
		Zone:     zone,
		Instance: instanceName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get instance %s: %w", instanceName, err)
	}

	return instance, nil
}

// StartInstance starts a stopped Compute Engine instance in the specified project and zone.
func (c *Client) StartInstance(projectID, zone, instanceName string) error {
	client, err := compute.NewInstancesRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create instances client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	op, err := client.Start(c.ctx, &computepb.StartInstanceRequest{
		Project:  projectID,
		Zone:     zone,
		Instance: instanceName,
	})
	if err != nil {
		return fmt.Errorf("failed to start instance %s: %w", instanceName, err)
	}

	if err := op.Wait(c.ctx); err != nil {
		return fmt.Errorf("failed to wait for instance %s to start: %w", instanceName, err)
	}

	return nil
}

// CreateAddress creates a new static IP address in the specified project and region.
func (c *Client) CreateAddress(projectID, region string, address *computepb.Address) (string, error) {
	client, err := compute.NewAddressesRESTClient(c.ctx)
	if err != nil {
		return "", fmt.Errorf("failed to create addresses client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	op, err := client.Insert(c.ctx, &computepb.InsertAddressRequest{
		Project:         projectID,
		Region:          region,
		AddressResource: address,
	})
	if err != nil {
		return "", fmt.Errorf("failed to create address: %w", err)
	}

	if err = op.Wait(c.ctx); err != nil {
		return "", fmt.Errorf("failed to wait for address creation: %w", err)
	}

	// Fetch the created address to get the IP
	createdAddress, err := client.Get(c.ctx, &computepb.GetAddressRequest{
		Project: projectID,
		Region:  region,
		Address: *address.Name,
	})
	if err != nil {
		return "", fmt.Errorf("failed to get created address: %w", err)
	}

	return *createdAddress.Address, nil
}

// GetAddress retrieves a static IP address by its name in the specified project and region.
func (c *Client) GetAddress(projectID, region, addressName string) (*computepb.Address, error) {
	client, err := compute.NewAddressesRESTClient(c.ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create addresses client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	address, err := client.Get(c.ctx, &computepb.GetAddressRequest{
		Project: projectID,
		Region:  region,
		Address: addressName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get address %s: %w", addressName, err)
	}

	return address, nil
}

// EnsureDNSManagedZone ensures that a DNS managed zone exists in the specified project.
func (c *Client) EnsureDNSManagedZone(projectID, zoneName, dnsName, description string) error {
	service, err := dns.NewService(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create DNS service: %w", err)
	}

	// Check if zone exists
	_, err = service.ManagedZones.Get(projectID, zoneName).Context(c.ctx).Do()
	if err == nil {
		// Zone exists
		return nil
	}

	// Create zone
	zone := &dns.ManagedZone{
		Name:        zoneName,
		DnsName:     dnsName,
		Description: description,
	}

	_, err = service.ManagedZones.Create(projectID, zone).Context(c.ctx).Do()
	if err != nil {
		return fmt.Errorf("failed to create DNS zone: %w", err)
	}

	return nil
}

// EnsureDNSRecordSets ensures that the specified DNS record sets exist in the given managed zone.
func (c *Client) EnsureDNSRecordSets(projectID, zoneName string, records []*dns.ResourceRecordSet) error {
	service, err := dns.NewService(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create DNS service: %w", err)
	}

	deletions := []*dns.ResourceRecordSet{}
	// Clean up existing records
	for _, record := range records {
		existingRecord, err := service.ResourceRecordSets.Get(projectID, zoneName, record.Name, record.Type).Context(c.ctx).Do()
		if err == nil && existingRecord != nil {
			deletions = append(deletions, existingRecord)
		}
	}

	if len(deletions) > 0 {
		delChange := &dns.Change{
			Deletions: deletions,
		}

		_, err = service.Changes.Create(projectID, zoneName, delChange).Context(c.ctx).Do()
		if err != nil {
			return fmt.Errorf("failed to delete existing DNS records: %w", err)
		}
	}

	change := &dns.Change{
		Additions: records,
	}

	_, err = service.Changes.Create(projectID, zoneName, change).Context(c.ctx).Do()
	if err != nil {
		return fmt.Errorf("failed to create DNS records: %w", err)
	}

	return nil
}

// DeleteDNSRecordSets deletes the given DNS record sets, ignoring those that no longer exist.
func (c *Client) DeleteDNSRecordSets(projectID, zoneName string, records []DNSRecordName) error {
	service, err := dns.NewService(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create DNS service: %w", err)
	}

	var deletions []*dns.ResourceRecordSet

	for _, record := range records {
		existing, err := service.ResourceRecordSets.Get(projectID, zoneName, record.Name, record.Rtype).Context(c.ctx).Do()
		if IsNotFoundError(err) {
			continue
		}

		if err != nil {
			return fmt.Errorf("failed to get DNS record %s: %w", record.Name, err)
		}

		deletions = append(deletions, existing)
	}

	if len(deletions) == 0 {
		return nil
	}

	if _, err = service.Changes.Create(projectID, zoneName, &dns.Change{Deletions: deletions}).Context(c.ctx).Do(); err != nil {
		return fmt.Errorf("failed to delete DNS records: %w", err)
	}

	return nil
}

// CreatePublicCAExternalAccountKey requests a fresh External Account Binding
// key pair from the Google Public CA, used to register an ACME account against
// https://dv.acme-v02.api.pki.goog/directory. The publicca.googleapis.com API
// must be enabled on the project.
func (c *Client) CreatePublicCAExternalAccountKey(projectID string) (string, string, error) {
	svc, err := publicca.NewService(c.ctx)
	if err != nil {
		return "", "", fmt.Errorf("failed to create publicca client: %w", err)
	}

	parent := fmt.Sprintf("projects/%s/locations/global", projectID)

	key, err := svc.Projects.Locations.ExternalAccountKeys.Create(parent, &publicca.ExternalAccountKey{}).Context(c.ctx).Do()
	if err != nil {
		return "", "", fmt.Errorf("failed to create public CA external account key: %w", err)
	}

	return key.KeyId, key.B64MacKey, nil
}

// EnsureStorageBucket creates a Cloud Storage bucket in the given project and
// location. It is idempotent: an already-existing bucket owned by the project is
// treated as success. The bucket lives in the project so it is removed together
// with the project on cleanup.
func (c *Client) EnsureStorageBucket(projectID, bucketName, location string) error {
	svc, err := storage.NewService(c.ctx)
	if err != nil {
		return fmt.Errorf("failed to create storage client: %w", err)
	}

	bucket := &storage.Bucket{
		Name:     bucketName,
		Location: location,
	}

	_, err = svc.Buckets.Insert(projectID, bucket).Context(c.ctx).Do()
	if err != nil {
		if apiErr, ok := err.(*googleapi.Error); ok && apiErr.Code == 409 {
			// Bucket already exists (owned by this project on re-runs).
			return nil
		}

		return fmt.Errorf("failed to create storage bucket %s: %w", bucketName, err)
	}

	return nil
}

// CreateHMACKey creates an HMAC key for the given service account, used for
// S3-compatible access to Cloud Storage. The secret is only returned at creation
// time, so callers must persist it. HMAC keys are removed together with the
// project on cleanup.
func (c *Client) CreateHMACKey(projectID, serviceAccountEmail string) (string, string, error) {
	svc, err := storage.NewService(c.ctx)
	if err != nil {
		return "", "", fmt.Errorf("failed to create storage client: %w", err)
	}

	key, err := svc.Projects.HmacKeys.Create(projectID, serviceAccountEmail).Context(c.ctx).Do()
	if err != nil {
		return "", "", fmt.Errorf("failed to create HMAC key: %w", err)
	}

	if key.Metadata == nil {
		return "", "", fmt.Errorf("HMAC key response missing metadata")
	}

	return key.Metadata.AccessId, key.Secret, nil
}

// Helper functions
func protoString(s string) *string { return &s }
func protoBool(b bool) *bool       { return &b }
func protoInt32(i int32) *int32    { return &i }
func protoInt64(i int64) *int64    { return &i }

// EnsurePrivateGoogleAccess enables private Google API access for an existing
// subnet and maps Google API names to the private VIP inside this VPC only.
func (c *Client) EnsurePrivateGoogleAccess(projectID, region, networkName, subnetName string) error {
	client, err := compute.NewSubnetworksRESTClient(c.ctx)
	if err != nil {
		return fmt.Errorf("creating subnet client: %w", err)
	}
	defer util.IgnoreError(client.Close)

	op, err := client.SetPrivateIpGoogleAccess(c.ctx, &computepb.SetPrivateIpGoogleAccessSubnetworkRequest{
		Project: projectID, Region: region, Subnetwork: subnetName,
		SubnetworksSetPrivateIpGoogleAccessRequestResource: &computepb.SubnetworksSetPrivateIpGoogleAccessRequest{PrivateIpGoogleAccess: protoBool(true)},
	})
	if err != nil {
		return fmt.Errorf("enabling private Google access: %w", err)
	}

	if err := op.Wait(c.ctx); err != nil {
		return fmt.Errorf("waiting for private Google access: %w", err)
	}

	service, err := dns.NewService(c.ctx)
	if err != nil {
		return fmt.Errorf("creating DNS service: %w", err)
	}

	const zoneName = "oms-private-googleapis"

	_, err = service.ManagedZones.Get(projectID, zoneName).Context(c.ctx).Do()
	if err != nil && !isGoogleAPINotFound(err) {
		return fmt.Errorf("reading private Google API DNS zone: %w", err)
	}

	if err != nil {
		_, err = service.ManagedZones.Create(projectID, &dns.ManagedZone{
			Name: zoneName, DnsName: "googleapis.com.", Description: "Google APIs for airgapped bootstrap nodes",
			Visibility: "private",
			PrivateVisibilityConfig: &dns.ManagedZonePrivateVisibilityConfig{Networks: []*dns.ManagedZonePrivateVisibilityConfigNetwork{{
				NetworkUrl: fmt.Sprintf("https://www.googleapis.com/compute/v1/projects/%s/global/networks/%s", projectID, networkName),
			}}},
		}).Context(c.ctx).Do()
		if err != nil {
			return fmt.Errorf("creating private Google API DNS zone: %w", err)
		}
	}

	return c.EnsureDNSRecordSets(projectID, zoneName, []*dns.ResourceRecordSet{
		{Name: "private.googleapis.com.", Type: "A", Ttl: 300, Rrdatas: []string{"199.36.153.8", "199.36.153.9", "199.36.153.10", "199.36.153.11"}},
		{Name: "*.googleapis.com.", Type: "CNAME", Ttl: 300, Rrdatas: []string{"private.googleapis.com."}},
	})
}

func isGoogleAPINotFound(err error) bool {
	var apiErr *googleapi.Error
	return errors.As(err, &apiErr) && apiErr.Code == 404
}
