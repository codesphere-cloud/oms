# Repository guidance

## Required checks

- Run focused package tests during development.
- Both `make test` and `make lint` must pass before completing Go code or test changes. Also run `make lint-changed` to check changes against `origin/main` and `golangci-lint run path/to/package` and fix all findings in all changed files to prepare for the new linter config. Fix failures before marking the work complete.

## Architecture and CLI conventions

- Wrap external dependencies behind small interfaces as much as practical, with concrete production implementations.
- Keep Cobra registration focused on command metadata and flags, and command execution focused on validation and orchestration. Keep reusable installation, bootstrap, and client logic in the corresponding `internal/` packages.
- Follow the existing command structure under `cli/cmd/` and its subpackages. Use `cli/cmd/util.GlobalOptions` for global options and `util.AddCmd` for command registration where applicable.
- Generally use verb-first commands and keep presentation in the command layer.
- Wrap errors with useful context and `%w`.
- Include the existing copyright/SPDX header in Go files and format changes with `gofmt`.

## pc-applications (ArgoCD) values

Charts move from the PC installer (plain Helm) to pc-applications (ArgoCD). OMS supplies each chart's values; the pc-applications chart decides whether it is deployed.

- Never write `enabled: true` for a pc-applications entry. The pinned pc-applications version enables it, in the same package that drops the installer install, so older packages keep working with a newer OMS. Write `enabled: false` only where the install configuration says the installation does not want the component.
- Do not use the package BOM to decide whether the PC installer still installs a chart. Packaging adds every chart pc-applications references to the package `bom.json`, so the chart is always listed.
- Treat `--skip-steps` and `operations.skip` as controls for work in the current install run. Never use them to change ArgoCD chart enablement or values. Derive chart state from the install configuration so a run that skips a step leaves existing Applications managed.
- Always pass the derived `valuesObject`, even while the entry is disabled. Merge the component's `override`, the `pcApps` block and `--pc-apps-values` last, so they still win.
- Reproduce the values the PC installer rendered for the same chart version. Compare `helm template` of the chart with the installer's values and with OMS's values; every difference must be explained in the PR, because ArgoCD adopts the running objects in place (LoadBalancer IPs, secrets and routing must not change).
- Read secrets from the private-cloud `cs-vault` entries the installer writes, not the chart defaults: those name SaaS-only vault keys (EC S3 outage, oms#1082). Pass vault references for ExternalSecrets; never resolve secrets into `valuesObject`, it ends up in plain text in the Application.
- Spell chart keys, step names and vault keys once as constants (`internal/installer/argocd/pcapps`).
- PR descriptions state the rollout order and that packages enabling the chart need this OMS version or newer. OMS is released first; until pc-applications enables the entry, the change must render nothing new.

## Testing

- Write all new and modified Go tests with Ginkgo v2 and Gomega. Use the existing suite setup and prefer external test packages. The standard `testing` package may be used only for the `RunSpecs` suite entry point.
- Write individual Ginkgo `It` cases with Gomega matchers. Do not use table-driven tests (`DescribeTable`, `Entry`, or loops over test cases).
- Use Mockery-generated mocks for external dependencies; do not hand-write dependency stubs or fakes.
- Wrap as many external dependencies as practical when writing tests. Avoid tests that write files or depend on elapsed time.
- Keep unit tests independent of live APIs, cloud infrastructure, and clusters. Keep integration tests separate using the existing `integration` build tag.

## Generated files

- After changing mocked interfaces, regenerate mocks with `go tool mockery`, configured in `.mockery.yml`. Do not manually edit generated mocks.
- Docs and licenses are auto-generated on PRs; no need to generate them locally.

## Code quality and review

- Keep control flow flat and complexity low. Prefer early returns and extract coherent validation or branching logic into clearly named subfunctions instead of deeply nested conditionals.
- Avoid unnecessary `else` branches after a branch returns. When a multi-branch conditional remains difficult to follow, move it into a subfunction that returns a result or error so the caller stays linear.
- Represent replaceable behavior and external dependencies with small interfaces and concrete production implementations. Do not pass collections of callback functions through commands or services; generate interface mocks with mockery for tests.
- Keep tests proportional to realistic contracts and failure modes. Cover meaningful boundaries and plausible failures, but avoid over-pessimistic cases for states already made impossible by types, validated inputs, or guaranteed lower-layer behavior. Document why a defensive case is realistic when that is not obvious.

## Pull requests

- Open pull requests with Conventional Commit titles so they trigger the automatic release flows. Use `update`, `refactor`, `fix`, or `feat` as the type, in the format `<type>: <description>` or `<type>(<scope>): <description>`.
