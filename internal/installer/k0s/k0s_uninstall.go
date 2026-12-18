// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"fmt"
	"slices"

	"github.com/codesphere-cloud/oms/internal/installer/files"
)

// K0sPackageBinaryPath is where the Codesphere package places the k0s binary on the nodes.
const K0sPackageBinaryPath = "/etc/codesphere/deps/kubernetes/files/k0s"

// K0sRebootCommand schedules a reboot and returns immediately, so the SSH session that runs it
// is not torn down by the reboot itself.
const K0sRebootCommand = "systemctl reboot --no-block"

// UninstallNodeIPs returns the unique IPs of all control plane and worker nodes of the
// install-config, control planes first.
func UninstallNodeIPs(installConfig *files.RootConfig) []string {
	var ips []string

	nodes := append(slices.Clone(installConfig.Kubernetes.ControlPlanes), installConfig.Kubernetes.Workers...)
	for _, n := range nodes {
		if n.IPAddress != "" && !slices.Contains(ips, n.IPAddress) {
			ips = append(ips, n.IPAddress)
		}
	}

	return ips
}

// UninstallScript returns a shell script that removes k0s from a node: it stops and disables
// the k0s services, runs k0s reset and deletes the k0s service units, data and config.
// Controllers (also with --enable-worker) run k0scontroller, dedicated workers run k0sworker,
// so both are handled. Missing services, binaries or files are tolerated, so the script also
// uninstalls partially installed or corrupted nodes and can be rerun safely.
//
// The script fails before deleting anything if a k0s service or kubelet is still running, as
// kubelet could remount pod volumes after the mount check below.
//
// If k0s reset fails, workload volumes may still be mounted below the k0s directories. The
// script unmounts them and exits with an error instead of deleting through a remaining mount,
// which would wipe the volume contents. A k0s directory that is itself a dedicated mount stays
// mounted and only its contents are deleted, as unmounting it would leave the stale state on
// the backing filesystem. Failed deletions also make the script fail, so the node is not
// reported as uninstalled.
//
// A failed k0s reset does not stop the uninstall, so corrupted nodes can still be cleaned, but
// the script fails at the end so the failed reset is reported. k0s reset is only run while
// /var/lib/k0s has contents, so a rerun after the deletion succeeds. A reboot is required
// afterwards, see K0sRebootCommand.
func UninstallScript() string {
	return fmt.Sprintf(`for svc in k0sworker k0scontroller; do
  systemctl stop "$svc.service" 2>/dev/null || true
  systemctl disable "$svc.service" 2>/dev/null || true
done
for svc in k0sworker k0scontroller; do
  if systemctl is-active --quiet "$svc.service"; then
    echo "error: $svc.service is still running, not deleting k0s" >&2
    exit 1
  fi
done
if pgrep -x kubelet >/dev/null 2>&1; then
  echo "error: kubelet is still running, not deleting k0s" >&2
  exit 1
fi
RESET_FAILED=
K0S="$(command -v k0s || true)"
if [ -z "$K0S" ] && [ -x %[1]s ]; then K0S=%[1]s; fi
if [ -z "$(ls -A /var/lib/k0s 2>/dev/null)" ]; then
  echo "/var/lib/k0s is empty or missing, skipping k0s reset"
elif [ -n "$K0S" ]; then
  "$K0S" reset || RESET_FAILED=1
else
  echo "k0s binary not found, skipping k0s reset"
fi
k0s_nested_mounts() { awk '$2 ~ "^/(var/lib/k0s|etc/k0s)/" { print $2 }' /proc/mounts | sort -r; }
for mnt in $(k0s_nested_mounts); do umount "$mnt" || true; done
if [ -n "$(k0s_nested_mounts)" ]; then
  echo "error: still mounted below /var/lib/k0s or /etc/k0s, not deleting them:" >&2
  k0s_nested_mounts >&2
  echo "reboot the node and run oms uninstall k0s again" >&2
  exit 1
fi
rm -f /etc/systemd/system/k0sworker.service /etc/systemd/system/k0scontroller.service || exit 1
for dir in /var/lib/k0s /etc/k0s; do
  if mountpoint -q "$dir"; then
    echo "$dir is a dedicated mount, deleting its contents only"
    find "$dir" -mindepth 1 -maxdepth 1 -exec rm -rf --one-file-system {} + || exit 1
  else
    rm -rf --one-file-system "$dir" || exit 1
  fi
done
systemctl daemon-reload
if [ -n "$RESET_FAILED" ]; then
  echo "error: k0s reset failed, the k0s files were removed but the node was not rebooted" >&2
  echo "check the node and run oms uninstall k0s again to reboot it" >&2
  exit 1
fi
`, K0sPackageBinaryPath)
}
