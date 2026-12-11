## oms download k0s

Download k0s Kubernetes distribution

### Synopsis

Download the k0s and k0sctl binaries to the OMS cache.
Defaults to the versions 'oms install k0s' expects, so a later installation finds
them in the cache and does not need internet access.

The binaries are always for Linux amd64, the platform k0s is installed on, so they
can also be downloaded on macOS or Windows and copied to the installation host.

The OMS cache is OMS_CACHE_DIR, or the oms directory in the user cache directory
(~/.cache/oms on Linux) when it is unset.

```
oms download k0s [flags]
```

### Examples

```
# Download k0s using the Go-native implementation
$ oms download k0s

# Download a specific version of k0s
$ oms download k0s --version 1.22.0

# Download a specific version of k0sctl
$ oms download k0s --k0sctl-version v0.35.0

# Force download even if k0s binary exists
$ oms download k0s --force

# Download without showing a progress bar
$ oms download k0s --no-progress

# Also download the airgap image bundle for that version into the OMS cache
$ oms download k0s --airgapped

# Also download the airgap image bundle for that version to the given file
$ oms download k0s --airgapped --path <file>

# With OMS_CACHE_DIR=<dir>, download k0s, k0sctl and the airgap image bundle into <dir> to copy to an airgapped host
$ oms download k0s --airgapped

```

### Options

```
      --airgapped[=true|false]     Also download the airgap image bundle for that version
  -f, --force[=true|false]         Force download even if k0s binary exists
  -h, --help[=true|false]          help for k0s
      --k0sctl-version string      Version of k0sctl to download (default "v0.35.0")
      --no-progress[=true|false]   Suppress the download progress bar
      --path string                File to save the airgap image bundle to (requires --airgapped; default: the OMS cache)
  -v, --version string             Version of k0s to download (default "v1.36.7+k0s.0")
```

### Options inherited from parent commands

```
      --verbose[=true|false]   Enable verbose output
```

### SEE ALSO

* [oms download](oms_download.md)	 - Download resources available through OMS

