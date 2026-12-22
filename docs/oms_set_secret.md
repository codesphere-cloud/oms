## oms set secret

Add or update a secret in the installation vault

### Synopsis

Add or update a vault secret. With no source flag, enter one hidden line.
For multiline values such as TLS certificates, use --file, --env or --stdin.
These preserve whitespace, including a final newline. Empty values are rejected.
New entries store a password unless --file-name specifies a vault file entry.
Updates preserve the existing username or file name.

```
oms set secret NAME [flags]
```

### Examples

```
  oms set secret apiToken
  oms set secret apiToken --env API_TOKEN
  oms set secret tlsCert --file tls.crt --file-name tls.crt
  oms set secret tlsCert --stdin < renewed.crt
```

### Options

```
      --age-key string       Path to the SOPS age key
      --env string           Read the value from this environment variable
      --file string          Read the value from this file
      --file-name string     File name to store for a new file entry
  -h, --help[=true|false]    help for secret
      --stdin[=true|false]   Read the value from standard input until EOF
      --vault string         Vault file to load or create (default "prod.vault.yaml")
      --vault-type string    Vault storage type (sops or unencrypted plain) (default "sops")
```

### Options inherited from parent commands

```
      --verbose[=true|false]   Enable verbose output
```

### SEE ALSO

* [oms set](oms_set.md)	 - Set installation values

