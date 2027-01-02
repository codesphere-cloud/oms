## oms install codesphere dependencies

Install Codesphere cluster dependencies (Phase 2)

### Synopsis

Install cluster dependencies for a Codesphere instance (Phase 2).
Runs ArgoCD install, vault secret sync, and pc-apps deployment first, then steps: set-up-cluster, ms-backends.
With postgres.mode in-cluster, provisions the CloudNativePG masterdata cluster after the dependency steps.
Requires the infrastructure phase to have completed successfully.
Pass --skip-steps argocd or add argocd to operations.skip to skip the ArgoCD pre-step.

```
oms install codesphere dependencies [flags]
```

### Examples

```
# Install cluster dependencies (including ArgoCD)
$ oms install codesphere dependencies -p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml

# Install cluster dependencies without the ArgoCD pre-step
$ oms install codesphere dependencies -p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml -s argocd

# Install cluster dependencies with custom pc-apps values files
$ oms install codesphere dependencies -p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml --pc-apps-values base.yaml --pc-apps-values dc-overlay.yaml

```

### Options

```
  -h, --help[=true|false]   help for dependencies
```

### Options inherited from parent commands

```
      --argo-force-conflicts[=true|false]   Force SSA ownership conflicts during ArgoCD install
      --argo-registry-ca string             Path to the certificate authority of the OCI registry, needed when its certificate is self-signed
      --argo-registry-url string            OCI registry URL for the ArgoCD Helm chart (defaults to registry.server from config.yaml)
      --argo-repo string                    Upstream ArgoCD chart repository; requires --argo-version (default "https://argoproj.github.io/argo-helm")
      --argo-values stringArray             ArgoCD values YAML file; packaged chart settings go under argo-cd (repeatable)
      --argo-version string                 Upstream ArgoCD Helm chart version; overrides the packaged chart
      --auto-approve[=true|false]           Auto approve confirmation prompts with default values (default true)
  -c, --config stringArray                  Path to a Codesphere Private Cloud configuration file (yaml). Can be specified multiple times and merged in order
      --direct-connection[=true|false]      Run shared installer steps on this machine, which must be able to reach the cluster nodes (default true)
  -f, --force[=true|false]                  Enforce package extraction
      --local-components[=true|false]       Run selected install components on the local host
      --local-config-dir string             Config directory for local install components
  -p, --package string                      Package file to use. This flag overrides the version specified in the configuration file.
      --pc-apps-values stringArray          pc-apps values YAML file (can be specified multiple times)
  -k, --priv-key string                     Path to the age private key (required for sops unless an age key environment variable is set)
      --registry string                     Registry host with optional port and repository path, without a scheme (overrides registry.server); Codesphere artifacts use <registry>/codesphere-cloud
  -s, --skip-steps strings                  Steps to be skipped. E.g. copy-dependencies, extract-dependencies, load-container-images, ceph, postgres, kubernetes, docker, argocd
      --timer[=true|false]                  Show how long each step took and a final timing summary table
      --vault string                        Path to the prod.vault.yaml file used for config templating
      --vault-secret-name string            Secret in the codesphere namespace the vault is written to (as source for ESO). (default "cs-vault")
      --verbose[=true|false]                Enable verbose output
```

### SEE ALSO

* [oms install codesphere](oms_install_codesphere.md)	 - Install a Codesphere instance

