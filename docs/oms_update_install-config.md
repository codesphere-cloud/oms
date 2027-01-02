## oms update install-config

Update an existing Codesphere installer configuration

### Synopsis

Update fields in an existing install-config after generating one initially.

This command allows you to modify specific configuration fields in an existing
config.yaml and prod.vault.yaml without regenerating everything. OMS will
automatically detect which dependent secrets and certificates need to be
regenerated based on the changes made.

For example, updating the PostgreSQL primary IP will trigger regeneration
of the PostgreSQL server certificates that include that IP address.

```
oms update install-config [flags]
```

### Examples

```
# Update PostgreSQL primary IP and regenerate certificates
$ oms update install-config --postgres-primary-ip 10.10.0.4 --config config.yaml --vault prod.vault.yaml

# Set the primary PostgreSQL hostname when mode is install
$ oms update install-config --postgres-server postgres-1 --config config.yaml --vault prod.vault.yaml

# Set the PostgreSQL connection address when mode is external
$ oms update install-config --postgres-server db.example.com:5432 --config config.yaml --vault prod.vault.yaml

# Update Codesphere domain
$ oms update install-config --domain new.example.com --config config.yaml --vault prod.vault.yaml

# Update Kubernetes API server host
$ oms update install-config --k8s-api-server 10.0.0.10 --config config.yaml --vault prod.vault.yaml

```

### Options

```
      --acme-custom-domains-eab-key-id string        External Account Binding key ID for custom-domain certificates (must differ from --acme-eab-key-id)
      --acme-custom-domains-eab-mac-key string       External Account Binding MAC key for custom-domain certificates
      --acme-dns01-provider string                   DNS provider for DNS-01 solver
      --acme-eab-key-id string                       External Account Binding key ID (required by some ACME providers)
      --acme-eab-mac-key string                      External Account Binding MAC key (required by some ACME providers)
      --acme-email string                            Email address for ACME account registration
      --acme-enabled[=true|false]                    Enable ACME certificate issuer
      --acme-issuer-name string                      Name for the ACME ClusterIssuer
      --acme-server string                           ACME server URL
      --age-key string                               Path to the age private key (required for sops unless SOPS_AGE_KEY or SOPS_AGE_KEY_FILE is set)
      --ceph-nodes-subnet string                     Ceph nodes subnet
      --ceph-ssh-user string                         Account cephadm uses to log in to the Ceph hosts instead of root
      --cluster-gateway-ips strings                  Cluster gateway IP addresses (comma-separated)
      --cluster-gateway-service-type string          Cluster gateway service type
      --cluster-public-gateway-ips strings           Cluster public gateway IP addresses (comma-separated)
      --cluster-public-gateway-service-type string   Cluster public gateway service type
  -c, --config string                                Path to existing config.yaml file (default "config.yaml")
      --custom-domains-cname-base-domain string      Custom domains CNAME base domain
      --dns-servers strings                          DNS servers (comma-separated)
      --domain string                                Main Codesphere domain
  -h, --help[=true|false]                            help for install-config
      --k8s-api-server string                        Kubernetes API server host
      --k8s-pod-cidr string                          Kubernetes Pod CIDR
      --k8s-service-cidr string                      Kubernetes Service CIDR
      --postgres-primary-ip string                   Primary PostgreSQL server IP
      --postgres-replica-ip string                   Replica PostgreSQL server IP
      --postgres-replica-name string                 Replica PostgreSQL server name
      --postgres-server string                       PostgreSQL server: primary hostname in install mode, connection address in external mode
      --public-ip string                             Public IP that custom domains' A records point to (public gateway IP)
      --ssh-key-type string                          Type of SSH keys generated for secrets missing from the vault (ecdsa for ECDSA P-384, rsa for RSA-4096); existing keys are kept (default "ecdsa")
      --vault string                                 Path to existing prod.vault.yaml file (default "prod.vault.yaml")
      --vault-type string                            Vault storage type (sops or plain) (default "sops")
      --with-comments[=true|false]                   Add helpful comments to the generated YAML files
      --workspace-hosting-base-domain string         Workspace hosting base domain
  -y, --yes[=true|false]                             Auto-approve every change to the vault (regenerated certificates and missing secrets)
```

### Options inherited from parent commands

```
      --verbose[=true|false]   Enable verbose output
```

### SEE ALSO

* [oms update](oms_update.md)	 - Update OMS related resources

