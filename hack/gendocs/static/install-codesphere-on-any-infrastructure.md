# Prepare infrastructure and install Codesphere

This guide describes how to prepare infrastructure for Codesphere without depending on a specific cloud provider.

> Choose the POC or production topology below, then increase capacity for the expected users, workspaces, storage consumption, and failure tolerance.

## What the installation builds

The installation uses a jumpbox as the single entry point into a private network. From there, OMS installs and configures PostgreSQL, Ceph, k0s, and the Codesphere platform.

```text
administrator
    |
    | SSH
    v
jumpbox
    |
    +-- PostgreSQL node
    +-- 3 or more Ceph nodes
    `-- 3 or more k0s nodes

Internet
    |
    +-- platform gateway IP       -> cs.<base-domain> and *.cs.<base-domain>
    +-- workspace gateway IP      -> <dc-id>.<base-domain> and *.<dc-id>.<base-domain>
    `-- workspace SSH proxy IP    -> *.<dc-id>.ssh.<base-domain>
```

The installer can manage PostgreSQL, Ceph, and Kubernetes on these machines. An external PostgreSQL database or an existing Kubernetes cluster can also be described in the install configuration, but those alternatives are outside the topology covered by this guide.

## 1. Collect the required inputs

Decide on the following before provisioning anything:

- A base domain whose DNS zone you can change.
- A datacenter ID, name, city, and country code.
- Stable private IP addresses for every machine.
- A public IP address for the jumpbox. This is separate from the service addresses and should accept SSH only from trusted administrator networks.
- Three stable, externally reachable service IP addresses: platform gateway, workspace gateway, and workspace SSH proxy.
- GitHub Container Registry credentials supplied by Codesphere. Codesphere nodes currently pull images directly from `ghcr.io`, and customers must request the required username and token from Codesphere.
- Access to the Codesphere package portal.
- An initial cluster administrator email, if desired.
- OAuth credentials for each Git provider or OIDC provider that users will use.
- An SSH key with administrative access to all hosts.

Git provider credentials must be supplied as complete sets. For example, a GitHub App needs its app name, client ID, and client secret; an OIDC provider needs its issuer URL, client ID, and client secret.

## 2. Provision the machines

Provision x86-64 machines and choose a topology based on the purpose of the installation.

### Minimum supported versions

Codesphere requires:

- Ubuntu 22.04 LTS or a newer supported version, or RHEL 9.6 (other RHEL releases and derivatives such as Rocky Linux or AlmaLinux are not supported)
- Kubernetes 1.31 or newer
- Ceph 18.2 or newer

The Kubernetes and Ceph minimums also apply when those components are installed or managed outside OMS.

### POC topology

Use this compact topology for proofs of concept, evaluation, and other non-production environments:

| Role | Count | Per machine | Storage | Public IP |
| --- | ---: | --- | --- | --- |
| Jumpbox | 1 | 2 vCPU, 4 GiB RAM | 50 GiB SSD root disk | Yes |
| PostgreSQL | 1 | 2 vCPU, 8 GiB RAM | 200 GiB SSD root disk | Not required |
| Ceph | **3** | 8 vCPU, 32 GiB RAM | 50 GiB SSD root, one 10 GiB DB/WAL disk, and one 250 GiB data disk | No |
| Combined k0s control plane and worker | **3** | 8 vCPU, 32 GiB RAM | 200 GiB SSD root disk | No |

All three k0s nodes participate in the control plane and also provide workload capacity. This topology keeps the machine count low, but it does not provide the same maintenance and failure headroom as the production topology. Do not use it for production workloads.

### Production baseline

Use separate control-plane and worker pools in production. Start with:

| Role | Starting count | Per machine | Storage | Public IP |
| --- | ---: | --- | --- | --- |
| Jumpbox | 1 | 2 vCPU, 4 GiB RAM | 50 GiB SSD root disk | Yes |
| PostgreSQL primary | 1 | 2 vCPU, 8 GiB RAM | 200 GiB SSD root disk | No |
| PostgreSQL replica | 1 recommended | 2 vCPU, 8 GiB RAM | 200 GiB SSD root disk | No |
| Ceph | **4 or more** | 16 vCPU, 64 GiB RAM | 50 GiB SSD root, one 10 GiB DB/WAL disk, and one or more 500 GiB data disks | No |
| Dedicated k0s control plane | **3** | 4 vCPU, 8 GiB RAM | 50 GiB SSD root disk | No |
| Dedicated k0s worker | **3 or more** | 16 vCPU, 64 GiB RAM | 200 GiB SSD root disk | No |

Three control-plane nodes provide control-plane quorum and high availability. Start the separate worker pool with at least three 16-vCPU, 64-GiB machines, then scale it for workload CPU, memory, scheduling headroom, and the number of simultaneous node failures the platform must tolerate. Scale Ceph beyond four nodes and add data disks based on usable-capacity targets, replication overhead, recovery headroom, and growth.

Use 250 GiB Ceph data disks as the POC minimum and 500 GiB data disks as the production minimum. Present Ceph DB/WAL and data disks as distinct, unused block devices; do not format or mount them. For production, validate disk performance and size the DB/WAL device for the selected data devices and workload.

Use dedicated PostgreSQL storage and a replica when database availability is required. The POC topology keeps PostgreSQL on its root disk and has no replica.

Record the hostname and private IP of every host. Hostnames must be unique and resolvable consistently, either through internal DNS or `/etc/hosts`.

## 3. Create the private network

Place all machines on one private routed network. For example, use `10.10.0.0/20`. Any non-overlapping private CIDR is suitable if the same CIDR is recorded as `ceph.nodesSubnet` in the install configuration.

Provide unrestricted communication between Codesphere hosts on the private network. Kubernetes, Ceph, PostgreSQL, container registry, and SSH traffic all cross this network. If internal firewalls must be restrictive, derive and test an explicit port matrix for the selected Kubernetes and Ceph versions before installation.

OMS enables Calico WireGuard by default when generating a managed k0s cluster configuration. Before applying a new or regenerated configuration, verify WireGuard kernel support on every worker and allow UDP port `51820` between workers on the private network. Include control planes that run workloads. Use `oms init install-config --k8s-wireguard=false` or set `kubernetes.wireguard: false` in the install configuration to opt out before generating the k0sctl configuration.

WireGuard protects IPv4 pod traffic between participating nodes. Traffic on the same node or involving a node without WireGuard support can remain unencrypted. After installation, generate traffic between pods on different workers and check `sudo wg show` on both hosts for recent handshakes and increasing transfer counters. See [Calico's encryption guide](https://docs.tigera.io/calico/latest/network-policy/encrypt-cluster-pod-traffic) for platform requirements.

Hosts without public addresses need outbound access through NAT or an HTTP proxy. They must be able to reach package repositories, the selected container registry, certificate endpoints, and any source URLs referenced by the installer.

On RHEL, an HTTP proxy for package installation is configured with a `proxy=` line in the `[main]` section of `/etc/dnf/dnf.conf`.

Avoid CIDR overlap between the host network, Kubernetes pod network, Kubernetes service network, connected corporate networks, and VPNs.

## 4. Configure external access and firewalls

Reserve three stable external addresses and connect them to Kubernetes `LoadBalancer` services using the infrastructure's load-balancer implementation:

1. The platform gateway serves HTTP and HTTPS.
2. The public workspace gateway serves workspace HTTP and HTTPS traffic.
3. The workspace SSH proxy serves SSH traffic for workspaces.

On a public cloud, install and configure that provider's Kubernetes cloud controller or load-balancer integration. On bare metal or other infrastructure without a native implementation, configure MetalLB with an address pool containing the reserved addresses. The addresses must remain stable across service and node restarts. If the integration can be completed only after Kubernetes is running, finish it in [section 14](#14-complete-the-infrastructure-integration).

Apply these boundary firewall rules:

| Source | Destination | Ports | Purpose |
| --- | --- | --- | --- |
| Trusted administrator networks | Jumpbox | TCP 22 | Administration |
| Internet | Platform gateway | TCP 80, 443 | Codesphere UI and API; ACME HTTP-01 when used |
| Internet | Workspace gateway | TCP 80, 443 | Hosted workspaces and custom domains |
| Internet | Workspace SSH proxy | TCP 22 | Workspace SSH |
| Codesphere private network | All Codesphere hosts | All required internal traffic | Kubernetes, Ceph, PostgreSQL, registry, and SSH |
| Codesphere hosts | Internet or approved proxies | Required outbound traffic | Packages, images, certificates, and integrations |

Do not expose SSH or PostgreSQL to `0.0.0.0/0`. PostgreSQL TCP 5432 normally needs to be reachable only from Codesphere hosts and approved administration or monitoring networks.

## 5. Establish administrative SSH access

Configure the jumpbox as the only public SSH entry point. The jumpbox must be able to connect as an administrative user to every private host, and the hosts must be able to connect to one another where required by Ceph and k0s installation.

The installation workflow uses direct root SSH and SSH agent forwarding. RHEL images commonly restrict root SSH login, so check `PermitRootLogin` in `/etc/ssh/sshd_config` on each host. If organizational policy forbids root SSH, provide an equivalent privileged automation path and verify it with the installer before proceeding. Protect the private key, restrict ingress to trusted source ranges, and use host-key verification in a production workflow.

From the jumpbox, verify every host:

```bash
ssh root@<postgres-private-ip> hostname
ssh root@<ceph-private-ip> hostname
ssh root@<k0s-private-ip> hostname
```

## 6. Tune every installation host

Apply and persist the following kernel settings on the PostgreSQL, Ceph, and k0s hosts:

```bash
cat >/etc/sysctl.d/99-codesphere.conf <<'EOF'
fs.inotify.max_user_watches=1048576
fs.inotify.max_user_instances=8192
vm.max_map_count=262144
EOF

sysctl --system
```

Verify the active values:

```bash
sysctl fs.inotify.max_user_watches
sysctl fs.inotify.max_user_instances
sysctl vm.max_map_count
```

Keep time synchronized on every host. Confirm that hostnames, private addresses, attached disks, DNS resolution, outbound connectivity, and SSH access survive a reboot before installing Codesphere.

### Additional preparation on RHEL 9

RHEL 9.6 images lack packages that Ubuntu images ship. `oms beta bootstrap-gcp --os rhel-9` installs them automatically; on hosts you provision yourself, complete these steps on the PostgreSQL, Ceph, and k0s hosts before the installation. Use the Extended Update Support (EUS) repositories to stay on RHEL 9.6.

Install the LVM tools that Ceph uses to create its OSDs and the SELinux policy that Docker requires:

```bash
dnf install -y lvm2 container-selinux
```

The installer's `docker` step only checks that Docker is running; it does not install Docker on RHEL. Install Docker CE from Docker's RHEL 9 repository. Remove `podman-docker` first, because it provides `/usr/bin/docker` and conflicts with `docker-ce`. Docker publishes one repository per major release, so pin the repository to `9` instead of `$releasever`, which carries the minor release on EUS images:

```bash
if rpm -q podman-docker >/dev/null 2>&1; then dnf remove -y podman-docker; fi

cat >/etc/yum.repos.d/docker-ce.repo <<'EOF'
[docker-ce-stable]
name=Docker CE Stable - $basearch
baseurl=https://download.docker.com/linux/rhel/9/$basearch/stable
enabled=1
gpgcheck=1
gpgkey=https://download.docker.com/linux/rhel/gpg
EOF

dnf install -y docker-ce docker-ce-cli containerd.io
systemctl enable --now docker.service
```

Leave SELinux in enforcing mode. If you run a container registry on the jumpbox with `podman`, add `:Z` to its bind mounts so that SELinux permits access to the mounted files, and add the registry certificate to the system trust store with `update-ca-trust` instead of `update-ca-certificates`.

In an air-gapped environment, hosts without internet access need a package proxy for these `dnf` commands. `oms beta bootstrap-gcp --airgapped` sets one up on the jumpbox automatically; see the [README](https://github.com/codesphere-cloud/oms#supported-host-operating-systems).

## 7. Prepare the jumpbox

Install [OMS](https://github.com/codesphere-cloud/oms) on the jumpbox together with `sops` and `age`. Pin and verify approved versions so the environment is repeatable.

The jumpbox needs these tools in `PATH`:

| Tool | Used for |
|---|---|
| `oms` | All installation commands. |
| `sops` | Encrypting and decrypting the installation vault. |
| `age-keygen` (from `age`) | Generating the vault's age identity and deriving its public key. |
| `curl`, `tar` | Downloading and unpacking tools, and checking that a registry or proxy answers. |
| `podman` | Only for a local container registry or package proxy on the jumpbox. |
| `docker` or `podman` | Only to build workspace images during `oms install codesphere` (`docker` is preferred when both exist). |
| `openssl`, `htpasswd` (`httpd-tools` or `apache2-utils`) | Only for a local container registry on the jumpbox. |

`oms beta bootstrap-gcp` downloads missing `sops` (v3.13.3, from GitHub) and `age` (v1.3.2, from `dl.filippo.io`) on its own. In an air-gapped environment, install them yourself before you start; OMS skips the download for tools it finds. See [Dependencies and network requirements](https://github.com/codesphere-cloud/oms#dependencies-and-network-requirements) for everything OMS downloads and which hosts it contacts.

The jumpbox must have enough free space for the installer package and extracted installation dependencies. Create a root-only secrets directory:

```bash
install -d -m 0700 /etc/codesphere/secrets
```

Installer packages are always browsed and downloaded from the Codesphere package portal. Set the portal API key in the environment of the user that will run OMS on the jumpbox:

```bash
export OMS_PORTAL_API_KEY='<portal-api-key>'
```

The API key must remain set for subsequent OMS portal operations. Supply it through an approved secret manager or protected session setup, and do not commit it to a shell profile, image, or source repository.

## 8. Prepare access to GitHub Container Registry

Codesphere images are pulled directly from GitHub Container Registry. Every k0s node must have outbound HTTPS access to `ghcr.io` and the related GitHub package endpoints.

Request the GHCR username and token from Codesphere before generating the install configuration. Customer-created GitHub personal access tokens do not automatically have access to the private Codesphere packages.

> **Registry authentication is currently in a transitional stage.** For now, Codesphere provides separate GHCR credentials, and the token must be supplied to the install-configuration workflow as the registry password. A future version will use OMS portal authentication for registry access, removing the need to request and configure a separate GHCR token.

Keep the token ready for the configuration-generation step, but do not write it into shell history or `config.yaml`. Store it only in `prod.vault.yaml` as `registryPassword`, as shown below. Unauthenticated pulls or a token without package access will cause the platform installation to fail.

## 9. Generate the install configuration and secrets

The OMS command for configuration generation is `oms init install-config`. It creates both inputs required by the installer:

- `config.yaml` describes the infrastructure, network, storage, registry, domains, authentication providers, plans, and enabled features.
- `prod.vault.yaml` contains generated passwords, private keys, certificates, and provider credentials. It is plaintext when generated and must be encrypted before it is stored or copied through an untrusted system.

Run the interactive generator from a trusted workstation or the jumpbox:

```bash
oms init install-config \
  --profile production \
  --config config.yaml \
  --vault prod.vault.yaml \
  --with-comments
```

### Choose an install configuration profile

The profile controls the default Codesphere software footprint, allowing the installation to fit differently sized infrastructure. It does not provision machines or automatically decide how many PostgreSQL, Ceph, control-plane, or worker nodes to use. The wizard or command flags must still describe the actual topology and IP addresses.

The profiles currently behave as follows:

| Profile | Intended use | Monitoring | Kubernetes resource behavior | Other differences |
| --- | --- | --- | --- | --- |
| `dev` or `development` | Small development and sandbox installations | Loki, Grafana, and Grafana Alloy are disabled | Applies the `noRequests` resource profile described below | Datacenter name defaults to `dev` |
| `minimal` | POC installations that need the normal monitoring stack with a reduced scheduling footprint | Loki, Grafana, and Grafana Alloy are enabled | Applies the same `noRequests` resource profile | Datacenter name defaults to `dev`; CloudNativePG operator, Barman Cloud plugin, and RGW load balancer are enabled |
| `prod` or `production` | Production installations | Loki, Grafana, and Grafana Alloy are enabled | Does not apply the reduced-resource overrides; charts retain their normal resource and replica defaults | Datacenter name defaults to `production` |

The `noRequests` resource profile used by `dev` and `minimal` removes CPU and memory requests from Codesphere services and supporting charts. It also reduces several supporting components to one replica, including ingress controllers, Loki components, RGW load balancer, and managed-service backends. Selected core Codesphere services retain two replicas, but their resource requests are set to zero. This makes the Kubernetes scheduler accept a smaller cluster, but it removes resource guarantees and reduces failure tolerance. Do not interpret successful scheduling with this profile as proof that the hosts have enough real CPU or memory under load.

All profiles start with the same common infrastructure defaults, including Codesphere-managed Kubernetes, installed PostgreSQL, Ceph, `LoadBalancer` gateways, disabled MetalLB, and placeholder localhost addresses. They also start with the standard workspace and hosting plan defaults. Replace all placeholder topology, domain, registry, and secrets values during the wizard or configuration review.

Use `minimal` for the POC topology described in section 2 and `production` for the production baseline. Use `dev` only when disabling the bundled monitoring components is appropriate.

> **Optional Ansible inventory:** Users who already maintain host topology in an Ansible inventory can import it with `--ansible-inventory inventory.yaml`. OMS reads the optional `k8s-cp`, `k8s-workers`, and `ceph` groups; each host needs a `private_ip`. For example:
>
> ```yaml
> k8s-cp:
>   hosts:
>     cp-1:
>       private_ip: 10.10.0.11
> k8s-workers:
>   hosts:
>     worker-1:
>       private_ip: 10.10.0.21
> ceph:
>   hosts:
>     ceph-1:
>       private_ip: 10.10.0.31
> ```

Interactive mode is enabled by default. In that mode, the profile seeds the wizard, while individual non-interactive configuration flags are not applied. For automation, pass `--interactive=false` and provide every required value through flags and the profile. Treat a non-interactive validation failure as a missing or inconsistent input rather than bypassing it.

### Generated SSH keys

The vault holds two SSH keys that OMS generates: the cephadm key that Ceph uses for root SSH between its hosts, and the host key of the SSH workspace proxy. By default they are ECDSA P-384 keys, which RHEL 9 hosts in FIPS mode accept. Pass `--ssh-key-type rsa` to generate RSA-4096 keys instead if your hosts cannot use ECDSA. The flag applies in interactive and non-interactive mode.

The key type only affects keys the vault does not have yet. `oms update install-config` accepts the same flag for missing keys and keeps existing ones, so an installation created with RSA keys keeps them.

After generation, set the registry section in `config.yaml` to:

```yaml
registry:
  server: ghcr.io
  replaceImagesInBom: false
  loadContainerImages: false
```

`oms init install-config` defaults `pcApps.chartsRegistry` to
`<registry.server>/codesphere-cloud/charts`, preserving an existing override.
If you change `registry.server` afterwards, update `pcApps.chartsRegistry` too.
For older configs without this value, installation defaults child chart sources
to Argo CD's configured OCI repository. `--pc-apps-values` can override it.

As part of install-config generation, set the existing registry entries in `prod.vault.yaml` to the GHCR username and token supplied by Codesphere. The token is the registry password:

```yaml
secrets:
  - name: registryUsername
    fields:
      password: <codesphere-provided-ghcr-username>
  - name: registryPassword
    fields:
      password: <codesphere-provided-ghcr-token>
```

The username is intentionally stored in the `password` field used by the installer secret format. Keep both values in the vault and never place the token directly in `config.yaml`.

Review the generated files and ensure they describe the actual infrastructure:

- `dataCenter` contains the intended ID, name, city, and country code.
- `secrets.baseDir` is `/etc/codesphere/secrets` when following this layout.
- `postgres.primary` contains the PostgreSQL hostname and private IP, or `postgres.mode` describes the external database.
- `ceph.nodesSubnet` matches the private host network.
- `ceph.hosts` lists three hosts for a POC or at least four hosts for production, with exactly one initial master.
- `ceph.csiKubeletDir` is `/var/lib/k0s/kubelet` when Codesphere manages k0s. On other Kubernetes distributions, set it to the kubelet root directory of the nodes; otherwise the Rook CSI plugins stay in `ContainerCreating`. OMS passes the value to the Rook CSI settings of the `rook-ceph` application.
- Each Ceph OSD definition selects only the intended, empty data and DB/WAL devices.
- `kubernetes.apiServerHost` is the first control-plane node's private IP, or a stable load-balancer address or DNS name when using multiple control-plane nodes.
- `kubernetes.controlPlanes` and `kubernetes.workers` assign every k0s node to its intended role. The production baseline uses three dedicated control-plane nodes and a separate worker pool:

  ```yaml
  kubernetes:
    managedByCodesphere: true
    wireguard: true
    apiServerHost: 10.10.0.11
    controlPlanes:
      - ipAddress: 10.10.0.11
      - ipAddress: 10.10.0.12
      - ipAddress: 10.10.0.13
    workers:
      - ipAddress: 10.10.0.14
      - ipAddress: 10.10.0.15
      - ipAddress: 10.10.0.16
  ```

  Always list at least three addresses under `controlPlanes` for a highly available control plane. Dedicated worker addresses go under `workers`; increase that list for the expected workload CPU, memory, and failure tolerance.

  The interactive `oms init install-config` wizard asks separately for the comma-separated control-plane and worker IPs.

  k0s supports combined control-plane/worker nodes. However, the current OMS k0sctl configuration generator treats an IP present in both lists as control-plane-only and ignores the duplicate worker entry. Until combined-role generation is supported by OMS, use dedicated control-plane and worker entries in this workflow.
- The platform and public gateways use `LoadBalancer`, or `ExternalIP` where that is the chosen integration.
- `codesphere.domain` is `cs.<base-domain>`.
- `codesphere.workspaceHostingBaseDomain` and the custom-domain CNAME base are `<dc-id>.<base-domain>`.
- The workspace SSH proxy application is enabled and assigned its reserved address.
- ACME or another certificate issuer is configured for the selected DNS and load-balancer design.
- Git provider and OIDC redirect URLs use the final `https://cs.<base-domain>` address.
- The registry server is `ghcr.io`, `replaceImagesInBom` and `loadContainerImages` are `false`, and the vault contains valid `registryUsername` and `registryPassword` entries.

Use only annotations supported by the selected load-balancer implementation, or omit annotations when the implementation honors `loadBalancerIP` directly.

## 10. Encrypt and place the secrets

Generate an age identity on the jumpbox and make it readable only by root:

```bash
age-keygen -o /etc/codesphere/secrets/age_key.txt
chmod 0600 /etc/codesphere/secrets/age_key.txt
```

Copy the generated files to the jumpbox, then encrypt the vault there:

```bash
install -m 0600 config.yaml /etc/codesphere/config.yaml
install -m 0600 prod.vault.yaml /etc/codesphere/secrets/prod.vault.yaml

sops --encrypt --in-place \
  --age "$(age-keygen -y /etc/codesphere/secrets/age_key.txt)" \
  /etc/codesphere/secrets/prod.vault.yaml
```

Back up `config.yaml`, the encrypted vault, and the age identity to an approved secret store. The age identity is required to recover or update the installation. Never commit the plaintext vault or age identity to source control.

## 11. Configure DNS

Create these records after the three stable addresses are allocated:

| Record | Kubernetes service | Target |
| --- | --- | --- |
| `cs.<base-domain>` | `gateway-controller` | Platform gateway IP |
| `*.cs.<base-domain>` | `gateway-controller` | Platform gateway IP |
| `<dc-id>.<base-domain>` | `public-gateway-controller` | Workspace gateway IP |
| `*.<dc-id>.<base-domain>` | `public-gateway-controller` | Workspace gateway IP |
| `*.<dc-id>.ssh.<base-domain>` | `ssh-workspace-proxy` | Workspace SSH proxy IP |

Use a short TTL such as 300 seconds during initial setup. Depending on the DNS provider and network design, the records may be A/AAAA, alias, or load-balancer records. Ensure the certificate solver can update DNS when using DNS-01, or that TCP 80 reaches the platform gateway when using HTTP-01.

Some cloud-controller and load-balancer integrations assign external IP addresses only after Kubernetes and the provider integration are running. If the three addresses are not known yet, defer creating and verifying these records until [section 14](#14-complete-the-infrastructure-integration), then return to this table with the assigned addresses. Otherwise, verify every record from outside the private network before continuing.

## 12. Obtain the installer package

Browse the available Codesphere packages and download the selected installer build on the jumpbox:

```bash
oms list packages
oms download package --version <version>
```

## 13. Install Codesphere

Codesphere needs a secrets directory, but `oms install codesphere` does not have a separate `--secrets-dir` flag. Set the directory in `/etc/codesphere/config.yaml`:

```yaml
secrets:
  baseDir: /etc/codesphere/secrets
```

The configured directory should match the directory containing the file passed through `--vault`. Before installing, confirm that the directory and required files are present and readable only by root:

```bash
install -d -m 0700 /etc/codesphere/secrets
chmod 0600 /etc/codesphere/secrets/age_key.txt
chmod 0600 /etc/codesphere/secrets/prod.vault.yaml
test -r /etc/codesphere/secrets/age_key.txt
test -r /etc/codesphere/secrets/prod.vault.yaml
```

Run the installation from the jumpbox. The lite package does not contain the platform container images, so skip `load-container-images`; the cluster pulls them directly from GHCR using the credentials in the vault:

```bash
oms install codesphere \
  --config /etc/codesphere/config.yaml \
  --priv-key /etc/codesphere/secrets/age_key.txt \
  --vault /etc/codesphere/secrets/prod.vault.yaml \
  --package <downloaded-installer-lite-package>.tar.gz \
  --skip-steps load-container-images
```

### Skip installation steps

Skip steps make the installer resumable and allow it to work with prerequisites that are already installed or managed outside OMS. They are also useful when rerunning only a later phase after changing configuration. A skipped step is not validated or replaced by OMS, so skip it only when its result is already present or intentionally unnecessary; skipping a required prerequisite can make a later step fail.

Use `--skip-steps` for a single invocation, with multiple names separated by commas. To persist skips across future runs, add them to `config.yaml`:

```yaml
operations:
  skip:
    - load-container-images
```

The supported skip names are:

| Step | What skipping it bypasses |
| --- | --- |
| `copy-dependencies` | Copying packaged installation dependencies to the target hosts |
| `extract-dependencies` | Extracting the packaged dependencies on the target hosts |
| `load-container-images` | Loading images bundled in the deprecated full installer package; current lite packages pull images from GHCR, so skip this step |
| `sops` | Installing the SOPS dependency used for encrypted installation secrets |
| `docker` | Installing and configuring Docker on the target hosts |
| `postgres` | Installing and configuring the PostgreSQL instance described by the install configuration |
| `ceph` | Installing and configuring the Ceph cluster and OSDs |
| `kubernetes` | Installing and configuring the Codesphere-managed k0s cluster |
| `argocd` | The Argo CD bootstrap portion of the cluster-dependencies phase |
| `set-up-cluster` | Configuring cluster-level dependencies after the base infrastructure is ready |
| `ms-backends` | Installing the managed-service backend components |
| `codesphere` | Deploying the Codesphere platform itself |

> **The full installer package is deprecated.** Current installations should use `installer-lite.tar.gz` and skip `load-container-images`. The step remains available only for compatibility with legacy full packages.

For the installation in this guide, only `load-container-images` is skipped because `installer-lite.tar.gz` contains no platform images. Do not copy other skip steps into a rerun without checking which prerequisites already exist.

The combined command installs in this order:

1. Copies and extracts dependencies.
2. Skips loading bundled container images because the nodes pull them from GHCR.
3. Installs SOPS and the container runtime dependencies.
4. Installs or configures PostgreSQL.
5. Installs and configures Ceph.
6. Installs and configures k0s when Kubernetes is Codesphere-managed.
7. Installs Argo CD, cluster dependencies, and managed-service backends.
8. Installs the Codesphere platform.

The installation can also be run as the separate `infra`, `dependencies`, and `platform` phases when operational change control requires distinct checkpoints.

### Run masterdata PostgreSQL in Kubernetes

Set `postgres.mode` to `in-cluster` to provision masterdata with CloudNativePG during `oms install codesphere dependencies`. This also works when you run all three install phases together. The installer package determines how CloudNativePG is installed. Older packages install it through the Helm installer. Packages that enable the pc-applications `postgres-operator` Application require an OMS release that supplies its operator values. After the cluster dependency steps, OMS creates the masterdata database and waits for it to become ready. If an existing installation provides the operator, set `cluster.pgOperator.enabled: false` and `cluster.pgOperator.managedExternally: true`.

```yaml
postgres:
  mode: in-cluster
  migrationMode: in-cluster
  k8sManagedConfig:
    storageSize: 50Gi
    instances: 3
    synchronousReplicas: 1
```

New clusters use `ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgresql:16`, the PostgreSQL 16 image distributed with OpenFGA. Pods pull the current image for that tag when they start. Existing databases retain their image on reruns.

Storage defaults to one instance and a 10Gi volume using the cluster's default StorageClass. Use `instances`, `storageSize`, and `storageClass` under `k8sManagedConfig` to change those defaults. The same block accepts resource `requests` and `limits` and a `podAntiAffinityType` of `preferred` or `required`.

The platform phase reads the CNPG CA and uses the superuser password saved by the dependencies phase. Choose the migration connection with `postgres.migrationMode`.

- `in-cluster` requires an installer package containing the `database-setup` chart. The packaged installer runs the Job against the primary Service.
- `exposed` creates a temporary NodePort for the migration and removes it when the platform command returns. The migration runner must be able to reach a cluster node on the allocated port. Legacy packages run migrations from the installer host. Job-capable packages use the same NodePort from their Job. Codesphere itself connects through the internal Service.
- Omitting `migrationMode` uses the internal Service with Job-capable packages and the temporary NodePort with older packages.

## 14. Complete the infrastructure integration

If the selected infrastructure needs a Kubernetes cloud controller, install its supported provider integration and enable external cloud-provider mode on the k0s controller and workers. Use only manifests and service annotations intended for that infrastructure.

Confirm that the three services receive the reserved addresses:

```bash
/etc/codesphere/deps/kubernetes/files/k0s kubectl \
  get services -n codesphere -o wide | grep LoadBalancer
```

The `gateway-controller`, `public-gateway-controller`, and `ssh-workspace-proxy` services must retain their intended addresses. If the load-balancer implementation does not assign them from `config.yaml`, patch or annotate the services using that implementation's supported mechanism and then make the change persistent in the install configuration.

If DNS configuration was deferred because these external addresses were not available earlier, create and verify the records described in [section 11](#11-configure-dns) now.

## 15. Verify the installation

Complete these checks before handing over the environment:

1. All k0s nodes are `Ready`.
2. Ceph reports healthy and all expected OSDs are present on all three POC hosts or at least four production hosts.
3. The three load-balancer services have the reserved external addresses.
4. `https://cs.<base-domain>` presents a trusted certificate and loads Codesphere.
5. A workspace can be created, reached over HTTPS, and reached through the workspace SSH proxy.

Run the Codesphere smoke test when an API key for the environment is available:

```bash
oms smoketest codesphere --help
```

### Argo CD chart selection and upgrades

`oms install codesphere` (including its `dependencies` command) installs the
Codesphere `argocd` chart extracted from the installer package. Its version is
pinned by `components.argocd.files.chart.ociRef` in the package's merged BOM;
its upstream chart dependency is bundled and no upstream chart download is needed.

An existing `argocd` Helm release in the `argocd` namespace is upgraded only when
it uses the Codesphere `argocd` chart and the package contains a newer chart
version. Equal or newer installed versions are retained. Releases using upstream
`argo-cd` or an unknown chart are preserved. If the Helm release is absent, OMS
installs the packaged chart. Repository credentials, vault synchronization, and pc-applications
setup still run when the chart is retained. Use `--skip-steps argocd` to skip the
entire Argo CD pre-step instead.

`--argo-values` files target the wrapper chart: put upstream settings beneath
`argo-cd`, for example:

```yaml
argo-cd:
  server:
    replicas: 2
```

OMS disables the wrapper's `extraSecrets` by default during bootstrap and nests
registry certificate trust under `argo-cd.configs`. Explicit values
files override these defaults. When `registry.replaceImagesInBom` is enabled,
bootstrap image repositories use the same destination mapping as `oms copy package`.

Supplying `--argo-version` selects the official upstream `argo-cd` chart instead
of the packaged wrapper. In this mode `--argo-repo` can select a custom HTTP or
OCI repository, and `--argo-values` files use upstream settings at the root.
A custom `--argo-repo` requires `--argo-version`; without a version override the
packaged chart remains the default. Explicit upstream installs retain the
upstream installer's downgrade protection.

## Installing on an existing Kubernetes cluster

The `oms init install-config` wizard and CLI default to `classic`. Choose
`in-cluster` in the wizard or pass `--deployment-mode in-cluster` on the CLI.
Storage flags require an explicit `--deployment-mode in-cluster`. Use
`--storage-engine` to override the `existing-csi` default.
For example, select existing CSI storage with `--storage-engine existing-csi`,
`--workspace-storage-class customer-rwx`, and `--rwo-storage-class customer-rwo`.
Supply the existing cluster's CIDRs with `--k8s-pod-cidr` and `--k8s-service-cidr`
when generating the config non-interactively.

PostgreSQL and Prometheus both inherit `--rwo-storage-class`. Set
`--postgres-storage-class` or `--prometheus-storage-class` when a component
needs a different class. The generator defaults to managed PostgreSQL in
in-cluster mode.

A handwritten configuration can set `deployment.mode: in-cluster` directly. To install, run
`oms install codesphere -c config.yaml --vault prod.vault.yaml -k age_key.txt`
with the cluster's kubeconfig in the vault. The installer package must
include the CloudNativePG and database setup Job charts. The dependencies
phase deploys the CloudNativePG operator through `pc-applications`. By default, OMS
provisions the `masterdata` cluster and waits for it to be ready. Before Helm
starts the migration Job, OMS rechecks storage and PostgreSQL and publishes
the vault. The Job connects to the in-cluster read-write Service.

```yaml
deployment:
  mode: in-cluster
  storage:
    engine: existing-csi
    workspaceStorageClass: customer-rwx
    rwoStorageClass: customer-rwo
```

With `existing-csi`, omitted class names use the cluster default. The
workspace class must dynamically provision a `ReadWriteMany` filesystem.
Use `rwoStorageClass` for PostgreSQL, Prometheus, and workspace OpenSearch.
Use `postgresStorageClass` or `prometheusStorageClass` to override the class
for either component individually. Explicit StorageClass names must already
exist unless the selected engine creates them. Managed `masterdata` uses the
package's CNPG PostGIS image, defaulting to the newest packaged PostgreSQL 18
minor. Set a PostgreSQL major or minor version,
instances, or storage size under `postgres.k8sManagedConfig`.

To use an external platform PostgreSQL server, set `postgres.mode: external`
and `postgres.serverAddress`, or choose `external` in the wizard. In
non-interactive mode, use `--postgres-mode external --postgres-server HOST`.
Supply the external server credentials in the vault and any TLS settings in
the config. The Kubernetes migration Job must be able to reach that server.
OMS leaves the external database connection intact and skips provisioning and
waiting for the CNPG `masterdata` cluster. OpenFGA and managed PostgreSQL
services can still use the in-cluster CNPG operator.

Before installing into an existing cluster, use a populated SOPS vault.
For a fresh deployment with an existing config and vault, run
`oms update install-config --config config.yaml --vault prod.vault.yaml --age-key age_key.txt`
and approve adding missing generated secrets. Include the cluster kubeconfig
and registry credentials. CNPG pulls PostgreSQL from `registry.codesphere.com`.
Provide a Portal API key for that registry as either the primary registry
password or an additional registry password. GCP bootstrap adds the Portal
credentials to the vault automatically. For managed `masterdata`, OMS
prepares the superuser password in the vault before provisioning the database.
The CNPG Cluster references a Kubernetes Secret with that password. OMS reuses
an existing database credential on retries.

#### Provision Rook-Ceph

Set `deployment.storage.engine` to `rook-ceph` to have
`oms install codesphere dependencies` deploy the `rook-ceph` operator and `rook-ceph-cluster` through Argo CD.
Use an installer package whose `pc-applications` chart includes the Rook cluster entry. Rook uses the
`docker-regcred` Secret reflected from `cluster-config`. OMS waits for Ceph and its StorageClasses before
provisioning the database.
Provide an anchored `rookDevicePathFilter` matching only dedicated, unused
disks. The standard deployment needs at least three storage nodes. Set
`kubeletDir` for installations with a non-default kubelet root. Rook creates
the `codesphere` CephFS class for workspaces and the `codesphere-rbd` RBD
class for PostgreSQL and Prometheus by default. To use Rook CephFS
for workspaces with a different RWO provisioner, leave `workspaceStorageClass`
unset and set `rwoStorageClass` to the existing class.

The legacy `provider: rook-ceph` setting also selects Rook. In either case,
StorageClass overrides select existing classes for consumers. Rook still creates
`codesphere` and `codesphere-rbd`.

#### Provision local NFS storage

For a single-node installation, set `deployment.storage.engine: local`.
Set `deployment.storage.localPath` to an absolute directory on the node.
The default is `/var/lib/local-csi-provisioner`. The NFS CSI driver creates
the `local-rwx` StorageClass. It is the fallback for both workspace and RWO
claims in this mode. For an existing installation, move the data separately
before pointing the NFS server at a different directory.

```yaml
deployment:
  mode: in-cluster
  storage:
    engine: local
    localPath: /mnt/codesphere-data
```

The same `localPath` applies to `oms beta bootstrap-local --storage-engine local`
when supplied in its install config.

#### Bootstrap GCP with Rook-Ceph

On a fresh GCP project, use
`oms beta bootstrap-gcp multi-node --deployment-mode in-cluster` with the
usual bootstrap flags. This attaches one dedicated OSD disk per k0s node and
passes the Rook storage configuration to the Codesphere installer. The
jumpbox runs the same Linux amd64 OMS build. On other platforms, provide
that binary with `--remote-oms-binary`. This mode supports one data center
and supports `--airgapped` with the jumpbox registry. Air-gapped installs pull
the same packaged CNPG PostGIS image from that registry.
The pinned Rook v1.17.9 operator is outside Rook's documented support range
on the default k0s Kubernetes 1.36.
