## oms beta bootstrap-local

Bootstrap a local Codesphere environment

### Synopsis

Bootstraps a local Codesphere environment using a single Linux x86_64 Kubernetes cluster.
Rook/Ceph or a local CSI provisioner provides storage, and CNPG is used for the PostgreSQL database.
For local setups, use Minikube with a virtual machine on Linux.
Not for production use.

Environment variables:
  OMS_REGISTRY_PASSWORD  Registry password/token; prompts when unset.
  OMS_GIT_PASSWORD       Optional Git password/token for ArgoCD repository access.
  OMS_PORTAL_API_KEY     OMS portal API key for installer downloads with --install-version.
  OMS_PORTAL_API         Portal API URL (default: https://oms-portal.codesphere.com/api).
  OMS_WORKDIR            Installer working directory (default: oms-workdir).
  KUBECONFIG             Kubeconfig file(s); uses the current context (default: ~/.kube/config).
  HELM_DRIVER            Helm release storage driver (default: secret).
  XDG_CONFIG_HOME       Overrides the config directory searched for sops/age/keys.txt.

```
oms beta bootstrap-local [flags]
```

### Options

```
      --age-key string                       Path to the age private key (required for sops unless SOPS_AGE_KEY or SOPS_AGE_KEY_FILE is set)
      --base-domain string                   Base domain for Codesphere (default "cs.local")
      --ceph-device-filter string            Regular expression selecting Ceph block devices by name
      --ceph-device-path-filter string       Regular expression selecting Ceph block devices by path
      --codesphere-via-argocd[=true|false]   Deploy Codesphere through the cs-applications ArgoCD app of apps instead of Helm
      --expose-shared[=true|false]           Expose both Envoy Gateways and the SSH workspace proxy through one edge Gateway (single-node k0s)
      --feature-flags stringArray            Feature flags to enable in Codesphere installation (optional)
  -h, --help[=true|false]                    help for bootstrap-local
      --install-config string                Path to install config file (default: <install-dir>/config.yaml)
      --install-dir string                   Directory for config, secrets, and bundle files (default ".installer")
      --install-hash string                  Optional Codesphere package hash used to select a specific build
      --install-local string                 Path to a local installer package (tar.gz or unpacked directory)
      --install-version string               Codesphere version to install (downloaded from the OMS portal)
      --internal-flags stringArray           Internal flags to enable in Codesphere installation (optional) (default [headless-services,vcluster,vcluster-helm-integration,custom-service-image,ms-in-ls])
      --k0s[=true|false]                     Use k0s-specific configuration (required to deploy to k0s clusters)
      --merged-gateway[=true|false]          Serve platform, workspace and SSH traffic with one Envoy proxy on a non-confidential single-node k0s installation
      --pod-cidr string                      Service CIDR of the Kubernetes cluster. If not specified, OMS will try to determine it.
      --preview-flags stringArray            Preview flags to enable in Codesphere installation (optional) (default [openfga-authz,secret-management,sub-path-mount,workspace-ssh,virtual-machines])
      --profile string                       Profile to apply to the install config like resources (supported: dev, minimal, prod) (default "dev")
      --registry-url string                  Registry host with optional port and repository path, without a scheme; prerequisite charts use this registry unless additionalRegistries configures the codesphere registry (default "ghcr.io")
      --registry-user string                 Custom Registry username
      --secrets-file string                  Path to secrets file (default: <install-dir>/prod.vault.yaml)
      --service-cidr string                  Service CIDR of the Kubernetes cluster. If not specified, OMS will try to determine it.
      --storage-engine string                Storage engine (supported: rook-ceph, local) (default "rook-ceph")
      --timer[=true|false]                   Show how long each step took and a final timing summary table
  -y, --yes[=true|false]                     Auto-approve the local bootstrapping warning prompt
```

### Options inherited from parent commands

```
      --verbose[=true|false]   Enable verbose output
```

### SEE ALSO

* [oms beta](oms_beta.md)	 - Commands for early testing

