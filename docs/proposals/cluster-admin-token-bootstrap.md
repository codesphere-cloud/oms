# Unattended cluster-admin API token bootstrap

OMS currently seeds the Codesphere cluster-admin email. This proposal adds an opt-in way for install automation to exchange a short-lived credential for its first Codesphere Public API token. It depends on a Codesphere release implementing the bootstrap exchange.

## Installer behavior

- Keep `codesphere.clusterAdminEmail` as the configured identity. Require explicit bootstrap opt-in, a protected file with an operator-generated high-entropy credential, an absolute UTC expiry, and an explicit token output path. Keep plaintext out of install YAML, argv, shell output, and installer logs. Require cluster-admin and OpenFGA for this mode.
- Before deploying the platform, apply the digest and expiry as a separate Kubernetes Secret using the target installer kubeconfig. Scope this to the authoritative API site in a multi-datacenter installation. Keep the existing email-based flow available on its own.
- After deployment, call `POST /api/bootstrap/token` on the configured instance origin over verified HTTPS. Send the bootstrap credential in the bearer header and use an empty request body. Reject redirects. Retry explicit `503` responses with bounded backoff within the expiry window. Distinguish invalid or expired credentials, an unsupported platform endpoint, and an already consumed credential.
- Preflight the destination before attempting the exchange. Save the returned token atomically in an owner-only file and refuse to overwrite an existing destination. Print only the output path. Do not use the test-user or portal key workflow.
- On an ambiguous response, report that issuance may have succeeded. A `409` or output failure requires the operator recovery procedure. Never re-arm or overwrite an existing bootstrap credential on an ordinary install rerun.

## Delivery and tests

Gate the installer path on platform support and leave normal installations opt-in. Cover secret construction, endpoint origin and TLS behavior, response handling, retry limits, output failures, and output permissions in focused tests. Exercise one fresh unattended deployment using the returned token against a read-only cluster-admin endpoint, then verify a second exchange cannot mint another token.
