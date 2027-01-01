# Windows 11 Screen Time

A Windows 11 parental control project written in Go. Each child has a policy tied to their Windows account. Parents allow specific programs and websites, with optional time limits. Unrestricted school and productivity tools stay available when media time runs out.

## First release goal

The first release must let parents manage each child's program and website rules in a graphical interface without editing configuration files or running commands. A managed browser must enforce those rules, including blocking unlisted sites and ending access to an open site when its time runs out.

Before release, verify that players can see warning toasts during full-screen gameplay and that time expiry ends the current game, including games launched through Steam and streamed games.

## Planned features

- A strict allowlist of programs and websites per child, with unrestricted and time-limited entries.
- A shared daily media budget, with separate weekday and weekend settings.
- Allowed hours and individual daily limits for time-limited programs and websites.
- Required breaks after a configurable amount of use.
- Bonus minutes granted directly in the parent menu or redeemed offline from a signed, encrypted message sent by a parent.
- Separate usage history and limits for each child's Windows account.
- A password-protected parent interface for managing rules, granting time and reviewing usage.
- Enforcement of app restrictions and website restrictions in a managed browser.

The [specification](docs/specification.md#first-release-acceptance-criteria) describes the release criteria, proposed defaults and Windows enforcement design.

## Requirements

- Go 1.26.6 or newer within the Go 1.26 release line
- Git
- Git Bash on Windows for the documented commands
- Administrator PowerShell for Windows service registration and file permissions
- VS Code with the official Go extension is recommended

## Configure the console service

Use the [child profile JSON reference](docs/specification.md#console-service-configuration) to create a configuration file for `screentimed -config`.

To set up the registered Windows service and the interactive helper, follow the [Windows installation instructions](docs/specification.md#install-and-run-the-windows-service). For password setup and daily reports, see the [parent CLI instructions](docs/specification.md#parent-cli-setup-and-windows-smoke-test).

## Verify a milestone

Run the standard checks:

```console
go run ./cmd/projectctl check
```

Run the additional race detector when the local toolchain supports it:

```console
go run ./cmd/projectctl check --race
```

Validate the GitHub Actions workflow and run its project checks locally on Windows.

```console
go run ./cmd/projectctl quality-gate
```

GitHub Actions runs the quality gate on a Windows runner. Use the local command above for the same project checks on a Windows development machine with a race-capable Go toolchain.

## License

The project uses the [MIT License](LICENSE). The project tool includes code from Go Media Archive and retains its copyright attribution.


