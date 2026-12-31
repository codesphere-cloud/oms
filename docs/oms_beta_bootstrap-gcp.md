## oms beta bootstrap-gcp

Bootstrap GCP infrastructure for Codesphere

### Synopsis

Bootstrap GCP projects, service accounts, and VMs for a Codesphere cluster.
Running again with --install-version repeats every install step. k0s is reinstalled,
which restarts it, only in data centers where a node does not run --k0s-version with
its config script applied yet. To replace only Codesphere, add
--install-codesphere-only and --recover-config.
Not for production use.

Uses the multi-node installer. Use single-node for one VM.

```
oms beta bootstrap-gcp [flags]
```

### Options

```
      --acme-staging[=true|false]                 Use the Let's Encrypt staging ACME endpoint (certificates are not browser-trusted)
      --age-key string                            Path to the age private key (required for sops unless SOPS_AGE_KEY or SOPS_AGE_KEY_FILE is set)
      --airgapped[=true|false]                    Set up an airgapped installation: run a local container registry on the jumpbox, copy the package images into it and point the install config at it. k0s is installed from the k0s airgap image bundle. Firewall rules block internet egress of all VMs except the jumpbox, and the nodes install OS packages (e.g. Docker, LVM tools) through a package proxy on the jumpbox. Uses the generated self-signed ingress CA instead of ACME for certificates. Selects the local-container registry type and fails if another --registry-type is given. (default: false)
      --azure-devops-app-client-id string         Azure DevOps App Client ID (optional)
      --azure-devops-app-client-secret string     Azure DevOps App Client Secret (optional)
      --base-domain string                        Base domain for Codesphere (required)
      --billing-account string                    GCP Billing Account ID (required)
      --bitbucket-app-client-id string            Bitbucket App Client ID (optional)
      --bitbucket-app-client-secret string        Bitbucket App Client Secret (optional)
      --central-otel-endpoint string              Central OpenTelemetry collector endpoint. Needed when sending spans to central collector (optional)
      --central-otel-password string              Central OpenTelemetry password. Needed when sending spans to central collector (optional)
      --central-otel-span-metrics[=true|false]    Enable span metrics in Central OpenTelemetry export (default: false)
      --central-otel-username string              Central OpenTelemetry username. Needed when sending spans to central collector (optional)
      --ceph-os string                            Operating system of the Ceph VMs, overriding --os (default: ubuntu)
      --cluster-admin-email string                Email address of the initial cluster admin. Written to the install config and applied as the cluster-admin-email secret before the Codesphere platform is installed (optional)
      --codesphere-registry string                Codesphere registry used for single-node prerequisite charts and written to the "codesphere" entry of additionalRegistries in the install config; override only for development. Its password is read from OMS_PORTAL_API_KEY (default "registry.codesphere.com")
      --codesphere-via-argocd[=true|false]        Deploy Codesphere through the cs-applications ArgoCD app of apps instead of Helm. Passes --codesphere-via-argocd to the Codesphere installation (default: false)
      --config stringArray                        Local config.yaml file; repeat to merge in order before VM settings
      --create-test-user[=true|false]             Create a test user with API token on the bootstrapped instance for smoke testing (default: false)
      --custom-pg-ip string                       Custom PostgreSQL IP (optional)
      --datacenter-id int                         Datacenter ID (default: 1) (default 1)
      --datacenter-name string                    Datacenter name (default: dev) (default "dev")
      --deployment-mode string                    Deployment mode (classic or in-cluster); in-cluster uses CNPG and Rook-Ceph
      --dns-project-id string                     GCP Project ID for Cloud DNS (optional)
      --dns-zone-name string                      Cloud DNS Zone Name (optional) (default "oms-testing")
      --external-loki-endpoint string             External Loki endpoint for Grafana Alloy log forwarding (optional)
      --external-loki-secret string               External Loki password stored in the generated vault (optional)
      --external-loki-user string                 External Loki username for Grafana Alloy log forwarding (optional)
      --feature-flags stringArray                 Feature flags to enable in Codesphere installation (optional)
      --folder-id string                          GCP Folder ID (optional)
      --github-app-client-id string               GitHub App Client ID (required)
      --github-app-client-secret string           GitHub App Client Secret (required)
      --github-app-name string                    GitHub App Name (optional)
      --github-pat string                         GitHub Personal Access Token for pulling Codesphere images from ghcr.io (defaults to OMS_REGISTRY_PASSWORD). Required scope: read:packages. Team SSH key lookup with --github-team-org/--github-team-slug also requires read:org. Required for the local-container registry type when installing Codesphere.
      --github-team-org string                    GitHub organization used to fetch team SSH keys (optional, used with --github-team-slug). Requires --github-pat with at least the read:org scope.
      --github-team-slug string                   GitHub team slug used to fetch team SSH keys (optional, used with --github-team-org). Requires --github-pat with at least the read:org scope.
      --gitlab-app-client-id string               GitLab App Client ID (optional)
      --gitlab-app-client-secret string           GitLab App Client Secret (optional)
      --google-acme-issuer[=true|false]           Use Google Public CA as the ACME issuer instead of Let's Encrypt. External Account Binding credentials are obtained automatically via the publicca API (default: false)
  -h, --help[=true|false]                         help for bootstrap-gcp
      --install-codesphere-only[=true|false]      Re-install only Codesphere into an already bootstrapped project, e.g. to roll back to an earlier release. Passes --codesphere-only to the "oms install codesphere" the bootstrap runs on the jumpbox, and skips installing k0s and its config script. Requires --install-version or --install-local, and --recover-config (default: false)
      --install-config string                     Path to install config file (optional) (default "config.yaml")
      --install-config-template string            Initial config.yaml template, applied before --config files
      --install-hash string                       Codesphere package hash to install (default: none)
      --install-local string                      Install Codesphere from local package (default: none)
  -s, --install-skip-steps stringArray            Installation steps to skip during Codesphere installation (optional)
      --install-version string                    Codesphere version to install (default: none)
      --internal-flags stringArray                Internal flags to enable in Codesphere installation (optional) (default [headless-services,vcluster,vcluster-helm-integration,custom-service-image,ms-in-ls])
      --k0s-os string                             Operating system of the k0s, postgres and jumpbox VMs, overriding --os (default: ubuntu-24.04)
      --k0s-version string                        K0s version to use for bootstrapping (optional) (default "v1.36.8+k0s.0")
      --local-trace-endpoint string               Endpoint for exporting traces to an in-cluster storage (optional)
      --machine-type string                       GCP machine type override for all VMs (default: role-specific sizes; e2-standard-8 for a single VM)
      --multi-dc[=true|false]                     Bootstrap two data centers that share one PostgreSQL server but run separate Kubernetes and Ceph clusters. Doubles the Ceph and k0s nodes to 14 VMs (~100 vCPUs) and reserves 6 static IPs, so the region's CPU quota may need raising. Cannot be combined with --datacenter-id. (default: false)
      --oidc-client-id string                     OIDC OAuth provider Client ID (optional)
      --oidc-client-secret string                 OIDC OAuth provider Client Secret (optional)
      --oidc-issuer-url string                    OIDC OAuth provider issuer URL (optional)
      --oidc-provider-name string                 OIDC OAuth provider display name (optional)
      --openbao-engine string                     OpenBao engine name (default: cs-secrets-engine) (default "cs-secrets-engine")
      --openbao-password string                   OpenBao password (optional)
      --openbao-uri string                        URI for OpenBao (optional)
      --openbao-user string                       OpenBao username (optional) (default "admin")
      --os string                                 Operating system of every VM (options: rhel-9, ubuntu, ubuntu-24.04). ubuntu is Ubuntu 22.04; rhel-9 boots RHEL 9.6 with Extended Update Support, which GCP bills as a premium image. Default: Ceph VMs ubuntu, all other VMs ubuntu-24.04. Existing VMs keep their OS
      --pc-apps-values stringArray                pc-apps values YAML file passed unchanged to the Codesphere installation (can be specified multiple times, optional)
      --preemptible[=true|false]                  Use preemptible VMs for Codesphere infrastructure. Mutually exclusive with --spot-vms (default: false)
      --preview-flags stringArray                 Preview flags to enable in Codesphere installation (optional) (default [openfga-authz,secret-management,sub-path-mount,workspace-ssh,virtual-machines])
      --priv-key string                           Age private key for --vault (or use the age key environment variable)
      --project-name string                       Unique GCP Project Name (required)
      --project-ttl string                        Time to live for the GCP project. Cleanup workflows will remove it afterwards. (default: 2 hours) (default "2h")
      --prometheus-remote-write-password string   Prometheus remote write password stored in the generated vault (optional)
      --prometheus-remote-write-url string        Prometheus remote write URL (optional)
      --prometheus-remote-write-user string       Prometheus remote write username (optional)
      --recover-config[=true|false]               Recover previously generated install config from the jumpbox. This will overwrite the local config! (default: false)
      --region string                             GCP Region (default: europe-west4) (default "europe-west4")
      --registry-type string                      Container registry type to use (options: local-container, artifact-registry, github) (default: github) (default "github")
      --registry-user string                      Registry username for ghcr.io. Required for the GitHub registry type, and for the local-container registry type when installing Codesphere.
      --remote-oms-binary string                  Path to a local Linux amd64 OMS binary to copy to and use on the remote host instead of downloading a release (optional)
      --root-disk-size int                        Instance root disk size in GB (default: 50) (default 50)
      --secrets-dir string                        Directory for secrets (default: /etc/codesphere/secrets) (default "/etc/codesphere/secrets")
      --secrets-file string                       Path to secrets files (optional) (default "prod.vault.yaml")
      --spot-vms[=true|false]                     Use Spot VMs for Codesphere infrastructure. Falls back to standard VMs if spot capacity unavailable. (default: false)
      --ssh-private-key-path string               SSH Private Key Path (default: ~/.ssh/id_rsa) (default "~/.ssh/id_rsa")
      --ssh-public-key-path string                SSH Public Key Path (default: ~/.ssh/id_rsa.pub) (default "~/.ssh/id_rsa.pub")
      --ssh-quiet[=true|false]                    Suppress SSH command output (default: false)
      --timer[=true|false]                        Show how long each step took and a final timing summary table
      --vault string                              SOPS vault for config templating and initial install secrets
      --write-config[=true|false]                 Write generated install config to file (default: true) (default true)
      --zone string                               GCP Zone (default: europe-west4-a) (default "europe-west4-a")
```

### Options inherited from parent commands

```
      --verbose[=true|false]   Enable verbose output
```

### SEE ALSO

* [oms beta](oms_beta.md)	 - Commands for early testing
* [oms beta bootstrap-gcp cleanup](oms_beta_bootstrap-gcp_cleanup.md)	 - Clean up GCP infrastructure created by bootstrap-gcp
* [oms beta bootstrap-gcp multi-node](oms_beta_bootstrap-gcp_multi-node.md)	 - Bootstrap a multi-node Codesphere cluster on GCP
* [oms beta bootstrap-gcp postconfig](oms_beta_bootstrap-gcp_postconfig.md)	 - Run post-configuration steps for GCP bootstrapping
* [oms beta bootstrap-gcp restart-vms](oms_beta_bootstrap-gcp_restart-vms.md)	 - Restart stopped or terminated GCP VMs
* [oms beta bootstrap-gcp single-node](oms_beta_bootstrap-gcp_single-node.md)	 - Bootstrap k0s and Codesphere on one GCP VM

