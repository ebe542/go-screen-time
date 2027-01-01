# Screen Time Requirements and Design

## First release acceptance criteria

The first release requires both a graphical parent interface and working website filters in at least one supported browser on Windows 11. Verify the following on an installed system.

- **Parent interface.** After signing in, a parent can select a child, view the current rules and add, edit or remove programs and websites. The interface lets parents choose unrestricted or time-limited access and configure weekday and weekend budgets, allowed hours, individual limits and breaks. It explains invalid settings in plain language and shows which rules were saved. All these tasks must work without a terminal, JSON editing or knowledge of Windows account identifiers.
- **Browser enforcement.** In the child's account, an approved school site remains usable when media time runs out. An unlisted site is blocked even with time remaining, including when opened from a search result. A time-limited site is available only within its allowed hours and budget. When access ends, an open tab shows a block page and reopening the site remains blocked. Verify the same restrictions in private windows or verify that private browsing is disabled.
- **End-to-end check.** Ask a parent unfamiliar with the project to configure these rules through the interface and change a website limit. Verify that the browser applies the change, the rules survive a restart and another child's rules stay unchanged.
- **Full-screen games.** Complete the [full-screen game test](#full-screen-game-test) before release. Warnings must be visible during gameplay, and the game must close at the time limit.
- **Game launchers and streaming.** Complete the [launcher and streaming test](#launcher-and-streaming-test) before release. When access expires, the child must lose control of the running game and be unable to resume play while the block applies.

The [installation and startup requirements](#first-release-requirement-for-installation-and-startup) also apply, including offline bonus redemption and executable allowlist enforcement.

## Child accounts and allowlist

Each child uses a separate standard Windows account. Store the Windows security identifier (SID) as the account key and keep each child's rules, counters and grants separate. Parents manage one allowlist per child with entries for desktop programs and websites. Every entry is either unrestricted or time-limited. An unrestricted entry stays available during media blocks and consumes no media budget. A program or website requires an explicit matching entry even while media time is available. Accounts without a child profile are outside the child allowlist.

The desktop program scope starts with conventional executables. An app may have multiple explicitly configured executable paths for its launcher and game. Require unique path assignments within each child policy so that a foreground interval maps to one app. Validate configured paths and surface missing or changed paths in the parent menu. Windows sign-in, the desktop and required system components need a system exemption so parents can set up a child's allowlist without listing each component individually.

## Managed browsing

Authorize the browser executable through the program allowlist and apply the website entries to browsing within it. School portals, search engines and research sites can be explicitly approved without limits. A search result opens only if its destination matches a website entry. Parents can give a media site such as YouTube a time-limited entry. Unlisted destinations are blocked at all times.

Parents manage website entries in the graphical parent interface. A managed browser extension reports the active site to the local service and enforces access decisions, including switching an open tab to a block page when access ends. Use Firefox as a candidate for the first Windows feasibility test. Browser setup belongs to Windows administration. Verify that child policies apply to the intended accounts and cover private windows or prevent their use. Also verify that the browser stays available for approved sites and that a restricted site cannot remain usable in an open tab after its time runs out.

## Usage accounting

Count elapsed time while a time-limited app is in the foreground of an unlocked, active child session. In a managed browser, the active tab determines the website entry and the browser window must be in the foreground. Foreground time counts while the child is away from the keyboard. Background windows and tabs accrue no time. Count each interval once toward the child's shared media budget and once toward the current entry's daily total. Unrestricted use consumes no media time. Lock, sleep, sign-out and session switches stop charging the previous session. Missing observations are recorded as gaps and are excluded from totals.

Use elapsed time for measuring duration and a configured local time zone for calendar rules. Split intervals at calendar and policy boundaries. Budgets reset at local midnight, using the new day's weekday or weekend allowance. Persist counters, break state and bonus grants across service and machine restarts. Store timestamps in UTC and display them in the policy time zone.

## Daily limits and allowed hours

Set a shared daily media budget for weekdays and a separate one for weekends. Time-limited programs and websites draw from that budget and can have individual daily caps. Configure allowed hours for weekdays and weekends. Treat each window as inclusive at the start and exclusive at the end. An overnight schedule can use separate intervals on either side of midnight.

A time-limited entry is available while its schedule is open, no required break is active and it has time remaining. Regular usage requires time in both the shared budget and any configured individual cap. An app-specific bonus can cover usage of that app once either limit runs out. At the end of a window, block the entries covered by that schedule. Unrestricted entries and the Windows desktop remain available.

For example, a policy grants two hours on weekdays, three hours on weekends and use from 14:00 to 19:00. If a game has a 60-minute daily cap, playing it for an hour exhausts its allowance and leaves one hour of weekday budget available for other managed apps. The required break may temporarily suspend access before either daily limit is reached.

## Required breaks

With a 45-minute usage threshold and a 10-minute break, accumulate foreground use across all time-limited entries. A continuous 10-minute interval away from time-limited use clears the accumulated usage. Shorter interruptions preserve it. Once the threshold is reached, start a 10-minute block on all time-limited entries. Unrestricted apps and websites remain available during the break. The break elapses while the session is locked or the computer is asleep. At the end of the break, the usage counter for the next break starts at zero.

## Bonus time

Parents can grant minutes immediately in the password-protected parent menu on the child's PC. Away from the PC, either parent can create a signed and encrypted one-time message on their phone and send it to the child through a messenger. The child pastes the message into the application on the target PC, which processes it offline.

A shared grant increases the day's shared allowance. An app grant adds minutes usable only by that app, including after either daily limit is exhausted. Use these minutes only when the app would otherwise be blocked by a daily limit. Include that usage in actual usage totals and track bonus-funded minutes separately from regular budget consumption. In either case, bonus time expires at local midnight of the day it is granted or redeemed. The schedule and break rules still apply.

### One-time messages

During one-time pairing, each parent's phone registers its public verification key on the child's PC and obtains the PC's public encryption key. The public keys can be transferred manually, for example by QR code or file. Each parent keeps their private signing key on their phone, and the PC keeps its private decryption key. Each parent can issue messages independently.

The message contains a unique, random grant ID, the target PC, the child account, the requested bonus duration, an optional app ID and the redemption deadline. The phone signs the message and encrypts it for the target PC. The signed and encrypted message is the one-time code. The PC needs no pre-issued code record, code inventory or live connection to a parent's phone.

On redemption, the PC decrypts the message, verifies the signature against a registered parent key and checks the target PC, the authenticated child account and the deadline. Rate-limit failed attempts. Store the grant ID and the bonus grant in the same transaction so repeated or concurrent submissions yield at most one grant, including after a restart. Re-encrypting the same grant preserves its ID. A new grant gets a new ID even when the other details match.

The tested Go core supports direct grants, issuance and offline redemption of signed and encrypted messages, and durable replay protection in SQLite. Messages use an ASCII-armored OpenPGP block with a versioned JSON payload. The implementation uses GopenPGP v3 with the RFC 9580 profile.

The remaining work covers key pairing and private key storage, the parent and child interfaces, and an offline Windows test with two parent devices. The earlier database-issued code path remains available in the Go core. Its place in the user-facing workflow is undecided.

## Windows enforcement

Use a Go Windows service for policy decisions, durable state and enforcement. Use a Go helper in each interactive session for foreground observations and child notifications. Windows services run in Session 0, so the interactive helper supplies the observations from its own session. Resolve the foreground window to a process and validate the process image, account and session before recording usage or taking enforcement action. [Microsoft Learn on interactive services](https://learn.microsoft.com/en-us/windows/win32/services/interactive-services), [GetForegroundWindow](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-getforegroundwindow), [GetWindowThreadProcessId](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-getwindowthreadprocessid), [process and thread functions](https://learn.microsoft.com/en-us/windows/win32/procthread/process-and-thread-functions).

Prevent unlisted programs from launching under a child account. The Windows mechanism for launch-time enforcement still needs to be selected and validated. For a running time-limited app, warn the child before predictable limits. When a limit takes effect, request a graceful close where supported and enforce closure after a bounded grace period if the app stays open. Forced closure can lose unsaved work. Check the target with the same process handle before forced closure and scope every action to the matched executable, child account and session. Record enforcement failures and expose them to the parent.

Run the service and protect its binaries, configuration and usage database so standard child accounts cannot modify them. Authenticate and authorize local clients using Windows identity and restrict each client's operations. The service owns timekeeping and policy state. Treat session reports as observations, validate process ownership and report a missing helper as degraded monitoring. Trackable time and launch detection can have gaps if monitoring fails or a game resists closure. Local administrators can control the installed service.

### Foreground observation smoke test

Run this test from Git Bash in an interactive Windows session. Start the session helper from the repository root.

```bash
go run ./cmd/projectctl check
go run ./cmd/sessionhelper
```

1. Switch the foreground between two desktop applications. Each switch should produce a JSON line with status `foreground` and the complete executable path of the new foreground process.
2. Keep one application in the foreground for more than five seconds. A confirmation should report the same executable path.
3. Press **Win+L** to lock the session and then unlock it. Expect an `inactive` observation with an empty executable path at lock and a fresh foreground observation after unlock.
4. Press **Ctrl+C**. The helper should return control to the terminal.

### Foreground usage and SQLite smoke test

Use the full executable paths from the observation output. Start the helper in recording mode with a fresh database path.

```bash
test_dir=$(mktemp -d)
test_db=$(cygpath -w "$test_dir/foreground-test.db")

go run ./cmd/sessionhelper \
  -record-db "$test_db" \
  -timed-exe 'C:\Path\To\TimedApp.exe' \
  -unrestricted-exe 'C:\Path\To\UnrestrictedApp.exe'
```

The first run creates the database and applies the embedded migrations. Watch the `media_usage` field. It increases while the time-limited app is in the foreground. Switching to the unrestricted app books the final time-limited interval, then the total stays steady. Locking the session closes the current interval at the observed boundary. The time spent locked is excluded from the total.

Stop the helper with **Ctrl+C** and rerun the same `go run` command on the same local policy day, using the same database path. The first observation shows the persisted total. Time between the two runs remains unbooked.

### Console service configuration

Pass the profile JSON file to `screentimed` with `-config`. The filename is arbitrary. The examples use `profiles.json`. The console service uses the Windows local time zone for schedules and daily totals.

Get the SID from Git Bash running under the Windows account the profile applies to.

```bash
MSYS2_ARG_CONV_EXCL='*' whoami.exe /user
```

```json
{
  "children": [
    {
      "sid": "S-1-5-21-100-200-300-1001",
      "daily_budget": {
        "weekday_minutes": 120,
        "weekend_minutes": 180
      },
      "break": {
        "after_minutes": 45,
        "duration_minutes": 10
      },
      "apps": [
        {
          "id": "example-game",
          "executable_paths": [
            "C:\\Games\\Example\\game.exe",
            "C:\\Games\\Example\\launcher.exe"
          ],
          "policy": {
            "weekday_windows": [{"start": "14:00", "end": "19:00"}],
            "weekend_windows": [{"start": "10:00", "end": "19:00"}],
            "app_limit_minutes": 60
          }
        },
        {
          "id": "school-writer",
          "executable_paths": ["C:\\School\\writer.exe"]
        }
      ]
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `children` | Required array of child profiles. Each profile uses a distinct Windows account SID. |
| `daily_budget` | Required when an app or website has a `policy`. Both weekday and weekend allowances are required and use non-negative whole minutes. |
| `break` | Optional. When present, both the usage threshold and the break duration must be positive whole minutes. |
| `apps` | Program allowlist. Each entry has a unique ID within the profile and at least one absolute executable path. Multiple paths on one entry share its usage totals. An empty list allows no programs covered by the allowlist. |
| `policy` | Omit this field for an unrestricted app. With a policy, an empty or omitted window list means the app is unavailable on those days. |
| `app_limit_minutes` | Optional individual daily cap. Omit it to use the shared budget without an individual cap. A value of zero blocks usage under the regular app allowance. |

Use `HH:MM` for window boundaries. The start is inclusive and the end is exclusive. Use `00:00` to `24:00` for an all-day window. Split a window that crosses midnight into separate windows on each side of the day boundary. Double backslashes in JSON paths. The loader rejects unknown fields and ambiguous executable assignments.

#### Website rules in profiles.json

For initial setup, add a browser entry to the child's `apps` array. The installer imports the website rules into `rules.db`. Omit the browser's own `policy` so that approved school sites remain available when media time runs out.

```json
{
  "id": "firefox",
  "executable_paths": ["C:\\Program Files\\Mozilla Firefox\\firefox.exe"],
  "websites": [
    {"id": "school", "hostname": "schule.example"},
    {
      "id": "media",
      "hostname": "video.example",
      "policy": {
        "weekday_windows": [{"start": "14:00", "end": "19:00"}],
        "weekend_windows": [{"start": "10:00", "end": "20:00"}],
        "app_limit_minutes": 30
      }
    }
  ]
}
```

Use a unique ID for each app and website within the child profile. A website without a policy is unrestricted. A timed website uses the child's daily budget and break rule. Enter an ASCII hostname without a scheme, port, path or wildcard. Matching ignores case and requires the exact hostname. For example, `portal.schule.example` needs its own entry. Each browser has its own list.

The Go service can load these rules and evaluate a supplied hostname. Enforcing the decision during browsing requires the planned browser integration.

### Launch broker configuration

Save this example as `broker.json` alongside the example `profiles.json` above. Replace the sample SID and executable paths in both files with values from the target PC. Keep the same child SIDs, app IDs, and executable paths in both files. The observation service reads schedules and budgets from `profiles.json`. The broker reads executable paths from `broker.json` when it receives approved app IDs.

```json
{
  "exe_enforcement_mode": "AuditOnly",
  "baseline": [
    "%WINDIR%\\explorer.exe",
    "C:\\Program Files\\GoScreenTime\\sessionhelper.exe"
  ],
  "children": [
    {
      "sid": "S-1-5-21-100-200-300-1001",
      "apps": [
        {
          "id": "example-game",
          "executable_paths": [
            "C:\\Games\\Example\\game.exe",
            "C:\\Games\\Example\\launcher.exe"
          ]
        },
        {
          "id": "school-writer",
          "executable_paths": ["C:\\School\\writer.exe"]
        }
      ]
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `exe_enforcement_mode` | Defaults to `AuditOnly`. Set `Enabled` to enforce executable launch rules after verifying the complete Windows baseline on the target machine. |
| `baseline` | Required non-empty array of path strings. The broker always includes these paths in managed child launch grants. Use the actual installed helper path. The example uses a minimal audit baseline. |
| `children` | Required non-empty array of managed child accounts. Each child has its Windows SID and an app list. |
| `apps` | Each entry contains an app ID and its absolute executable paths. Use an empty array for a child who only needs the baseline. |
| `close_helper_path` | Optional absolute path to the installed helper for [closing apps after helper loss](#close-running-apps-after-helper-loss). |
| `restart_observation_pipe` | Optional local observation pipe name for [helper restart](#restart-the-monitoring-helper-after-a-disconnect). Requires `close_helper_path`. |

### Console service and named pipe smoke test

Run both commands from Git Bash in the active Windows console session. Use a separate SQLite database and a JSON profile for the current account SID. Configure one media app with an all-day window and a one-minute app limit. Set the shared weekday and weekend budgets above one minute. Add a school app without a `policy` field and leave a third app off the allowlist. Use the full executable paths from the observation output, with JSON escaping for backslashes.

Start the service in the first terminal.

```bash
go run ./cmd/screentimed \
  -config 'C:\Path\To\profiles.json' \
  -db 'C:\Path\To\usage.db'
```

Start the helper in the second terminal.

```bash
go run ./cmd/sessionhelper -pipe '\\.\pipe\go-screen-time-observations'
```

1. Keep the media app in the foreground until its limit is reached. The service should report `allowed` followed by `blocked`.
2. Switch to the school app and then to the third app. Expect `allowed` for the school app and `not_allowlisted` for the third app.
3. Stop and restart the helper. The service should report the old connection closing and assign a new connection ID.
4. Stop and restart both programs on the same local day with the same SQLite database. The media app should still be blocked on the first observation.

### Install and run the Windows service

Use Git Bash in the repository root to build the service and its interactive helper.

```bash
go build -o ./screentimed.exe ./cmd/screentimed
go build -o ./sessionhelper.exe ./cmd/sessionhelper
```

Open PowerShell as an administrator and change to the same repository root. Set `$profileSource` to a JSON file prepared using the [profile reference](#console-service-configuration). Save it as UTF-8 without a byte order mark. For parent access, first follow the [parent CLI setup](#parent-cli-setup-and-windows-smoke-test).

Run the following block for a fresh installation. The existing-path checks keep it from overwriting an installation. The service runs as LocalService and can modify only the database directory within the installation. Standard users can run the interactive helper from `Program Files`.

```powershell
$profileSource = (Get-Item -LiteralPath .\profiles.json -ErrorAction Stop).FullName
$root = Join-Path $env:ProgramData 'GoScreenTime'
$helperDir = Join-Path $env:ProgramFiles 'GoScreenTime'
$helper = Join-Path $helperDir 'sessionhelper.exe'
$exe = Join-Path $root 'screentimed.exe'
$config = Join-Path $root 'profiles.json'
$data = Join-Path $root 'data'
$db = Join-Path $data 'usage.db'

if ((Test-Path -LiteralPath $root) -or (Test-Path -LiteralPath $helper) -or
    (Get-Service -Name GoScreenTime -ErrorAction SilentlyContinue)) {
    throw 'An installation already exists. Use the update instructions below.'
}
Get-Item -LiteralPath .\screentimed.exe, .\sessionhelper.exe -ErrorAction Stop | Out-Null
New-Item -ItemType Directory -Path $root -ErrorAction Stop | Out-Null
icacls.exe $root /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-19:(OI)(CI)RX'
if ($LASTEXITCODE -ne 0) { throw 'Could not set service directory permissions.' }
icacls.exe $root /inheritance:r
if ($LASTEXITCODE -ne 0) { throw 'Could not remove inherited permissions.' }
New-Item -ItemType Directory -Path $data -ErrorAction Stop | Out-Null
icacls.exe $data /grant:r '*S-1-5-19:(OI)(CI)M'
if ($LASTEXITCODE -ne 0) { throw 'Could not set database directory permissions.' }
if (-not (Test-Path -LiteralPath $helperDir -PathType Container)) {
    New-Item -ItemType Directory -Path $helperDir -ErrorAction Stop | Out-Null
}
Copy-Item -LiteralPath .\screentimed.exe -Destination $exe -ErrorAction Stop
Copy-Item -LiteralPath .\sessionhelper.exe -Destination $helper -ErrorAction Stop
Copy-Item -LiteralPath $profileSource -Destination $config -ErrorAction Stop

$imagePath = '"{0}" -config "{1}" -db "{2}"' -f $exe, $config, $db
New-Service -Name GoScreenTime -BinaryPathName $imagePath -StartupType Manual -ErrorAction Stop
sc.exe config GoScreenTime obj= 'NT AUTHORITY\LocalService'
if ($LASTEXITCODE -ne 0) { throw 'Could not configure LocalService.' }
Start-Service -Name GoScreenTime -ErrorAction Stop
Get-Service -Name GoScreenTime
```

When the service shows `Running`, sign in to the child account and start the helper from a normal PowerShell terminal. Leave that terminal open while testing. Use `Ctrl+C` to stop the helper. Service startup and helper startup are separate steps. The installation above uses manual startup for both.

```powershell
& "$env:ProgramFiles\GoScreenTime\sessionhelper.exe" -pipe '\\.\pipe\go-screen-time-observations'
```

### Automated fresh installation

Put `install.ps1`, `screentimed.exe`, `sessionhelper.exe`, [`profiles.json`](#console-service-configuration), and [`broker.json`](#launch-broker-configuration) in the same source directory. The VM installation test used `AuditOnly` and a running Application Identity service.

Run the plan and source checks from the package directory before installing. The plan prints JSON, and the source check verifies the required files, JSON syntax, and the broker baseline shape.

```powershell
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File .\install.ps1 -Plan
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File .\install.ps1 -ValidateOnly
```

In elevated PowerShell, run the installer from a fresh machine state with empty local and effective AppLocker policies and the two service names and installation locations available.

```powershell
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File .\install.ps1
```

The script installs the service files in `%ProgramData%\GoScreenTime` and the interactive helper in `%ProgramFiles%\GoScreenTime`. It registers and starts `GoScreenTimePolicy` as LocalSystem and `GoScreenTime` as LocalService with an unrestricted service SID. Both services start automatically, and the observer depends on the broker. The script configures restart actions for both services.

The Windows 11 VM verification covered a fresh installation, automatic service startup after reboot, and automatic recovery after each service process was terminated. A second installer invocation rejected the existing installation before either configuration file or service process changed.

### First release requirement for installation and startup

The first release requires automated service installation, service startup and recovery, child helper startup, and creation and repair of the per-user toast shortcut. Complete the reboot and shortcut repair checks below before publishing the first release.

The first release also requires offline bonus redemption and executable allowlist enforcement. A parent must be able to issue a signed, encrypted bonus message on a separate device and send it to the child for redemption on the target PC without a network connection between the two devices. Verify that a valid message can be redeemed once and that redemption works after a service restart. Verify that an executable outside the child's allowlist is blocked at launch while Windows sign-in, sign-out, the desktop, and approved apps remain usable.

Configure the Windows Service Control Manager to start `GoScreenTime` automatically at boot and restart it after an unexpected failure. Register `sessionhelper` to start at sign-in for each configured child account. The helper should reconnect if it starts before the service is ready or if the service restarts. Windows should run the helper in the child's interactive session.

The installed helper checks `Go Screen Time.lnk` in the child's personal Start menu when it starts in pipe mode. It creates a missing shortcut and corrects an outdated target, arguments, or AppUserModelID. A valid shortcut needs no update. A temporary diagnostic executable leaves the shortcut alone. The Windows 11 VM test confirmed that child sign-in created the missing shortcut and that the 60-second and 30-second warnings appeared. Both warnings also appeared after the shortcut was removed and the next sign-in recreated it.

The installer registers one scheduled task per child SID in `profiles.json`. The task runs the installed helper with `-pipe` and `-headless` at that child's sign-in, in the child's interactive session with limited privileges. After a fresh installation and reboot in the Windows 11 VM, signing in as the administrator started no helper. Signing in as the child started exactly one helper and made `winver.exe` eligible for launch in the effective AuditOnly policy.

The Windows installation and release build uses `build-install.ps1` to build `sessionhelper.exe` with the Windows GUI subsystem. The scheduled task therefore starts the helper without opening a console window. The Windows 11 VM test confirmed that no console window appeared at child sign-in, exactly one helper ran, and foreground observations still enabled the `winver.exe` launch exception. For interactive diagnostics with console output, run `go run ./cmd/sessionhelper`.

When started with `-pipe`, the helper retries if the observation service is unavailable or the connection closes during an exchange. After connecting, it starts a fresh foreground monitor. In the Windows 11 VM, the same helper process delivered observations after a delayed service start and again after the observation service restarted. The broker-backed launch policy and optional close fallback are described under [executable launch control](#executable-launch-control).

### Update or diagnose an existing service

In an administrator PowerShell, inspect the registered executable, configuration and database paths.

```powershell
Get-CimInstance Win32_Service -Filter "Name='GoScreenTime'" |
    Format-List State, StartName, PathName
```

After rebuilding the binaries, stop the helper with `Ctrl+C`. In an administrator PowerShell in the repository root, set `$exe` to the registered executable path, then replace the binaries. The existing configuration and database stay at their registered paths.

```powershell
$exe = Join-Path $env:ProgramData 'GoScreenTime\screentimed.exe'
$helper = Join-Path $env:ProgramFiles 'GoScreenTime\sessionhelper.exe'

Stop-Service -Name GoScreenTime -ErrorAction Stop
Copy-Item -LiteralPath .\screentimed.exe -Destination $exe -ErrorAction Stop
Copy-Item -LiteralPath .\sessionhelper.exe -Destination $helper -ErrorAction Stop
Start-Service -Name GoScreenTime -ErrorAction Stop
Get-Service -Name GoScreenTime
```

Run `Restart-Service -Name GoScreenTime` from administrator PowerShell after editing the active JSON profile. If the helper reports `context deadline exceeded`, check the service state, the pipe name and whether the registered executable is the current build. Restarting a service reloads the executable at its registered path.

If the entire registered directory is missing, use the directory, permissions and copy commands in the installation section to prepare a fresh location. Choose an unused `$root` and keep any working copy of the helper. Skip the existing-registration check and the `New-Service` and `sc.exe config` commands for this repair. Verify `StartName` is `NT AUTHORITY\LocalService`, stop the registered service if it is running, and update its command line as follows. A new database starts with empty usage totals.

```powershell
$service = Get-CimInstance Win32_Service -Filter "Name='GoScreenTime'" -ErrorAction Stop
$imagePath = '"{0}" -config "{1}" -db "{2}"' -f $exe, $config, $db
$result = Invoke-CimMethod -InputObject $service -MethodName Change `
    -Arguments @{ PathName = $imagePath } -ErrorAction Stop
if ($result.ReturnValue -ne 0) { throw "Could not update service: $($result.ReturnValue)" }
Start-Service -Name GoScreenTime -ErrorAction Stop
Get-Service -Name GoScreenTime
```

### Reusable Windows smoke test profiles

Use the [app limit profile](smoke-profile-limit.json) to test a warning and close request after one minute of foreground use. Use the [break profile](smoke-profile-break.json) to test a one-minute break after one minute of use. Its five-minute app limit leaves time to resume after the break. Both profiles have all-day windows and include an unrestricted school app.

Copy the chosen template to a test configuration outside the repository. Replace the SID placeholder and both example executable paths with the actual values for the test account and apps. Use the executable that owns each foreground window. To test the parent CLI, also add the `parents` block from the [parent setup instructions](#parent-cli-setup-and-windows-smoke-test).

Point the registered test service to the copied profile and a fresh SQLite filename in its protected database directory. Use a different filename for each independent run so earlier usage, breaks, and overrides cannot affect it. Start the service and helper as described in the [Windows installation instructions](#install-and-run-the-windows-service).

- **App limit.** Keep the timed app in the foreground until the warning appears and the helper requests closure. Reopen it and confirm the limit still applies. Open the school app and confirm that it remains usable.
- **Break.** Keep the timed app in the foreground until the break starts. Confirm that the school app stays usable during the break. After the break has elapsed, reopen the timed app and confirm that it is available again.

### Registered Windows service smoke test

Use a profile with one time-limited application and leave it in the foreground under the child account for at least 70 seconds. Stop the helper, then use `Stop-Service -Name GoScreenTime` from administrator PowerShell and verify `Stopped` with `Get-Service`. Restart the service to check that it returns to `Running`.

To inspect the persisted decision in the same local day, stop the registered service again and run `& $exe -config $config -db $db` from the elevated PowerShell. Reconnect the helper and bring the media app to the foreground. Expect `blocked` on its first observation. Use the registered service for the warning and close test below.

### Windows warning and close smoke test

Use the registered `GoScreenTime` service and sign in to the test account so the installed helper can check its Start menu shortcut. For a manually launched diagnostic build, see [Register the toast shortcut](#register-the-toast-shortcut). The helper delivers warnings through Windows Runtime in the interactive session.

1. Configure a disposable desktop application with a one-minute app limit and all-day windows. Use a fresh app ID or a fresh test database, leave time in the shared daily budget, and omit the optional break rule. Restart the service after editing the profile.
2. Connect the helper to the registered service and keep the test app in the foreground. Expect a Windows toast with the executable name and remaining time. If the banner is absent, check the notification center with `Win+N` and look for `advance warning notification` in the helper output.
3. Keep the app in the foreground until the limit is reached. Expect the app to close normally or show its usual save prompt in response to `WM_CLOSE`.
4. Try to launch the same app again. With broker enforcement enabled, expect Windows to block the new launch after the broker removes the app's exception. Without broker enforcement, expect another close request when the app returns to the foreground.

The Windows 11 VM test with `Exe: Enabled` and PowerShell blocked displayed two toasts at the 60-second and 30-second warning thresholds. At the one-minute foreground limit, the app closed and Windows prevented a new launch.

#### Full-screen game test

On a Windows 11 PC, use a game that supports exclusive full-screen and borderless full-screen modes. Test each mode separately under a managed child account with the installed helper running and executable enforcement enabled. Use a disposable game session, a fresh one-minute app allowance for each run, all-day access, sufficient shared time and no break or bonus. Enable notification banners and record whether Windows automatically turns on Do Not Disturb during gameplay.

1. Keep the game in the foreground without switching windows. Check that the warning banners are visible over the game at the 60-second and 30-second thresholds. A notification visible only after leaving the game does not satisfy this check.
2. Continue playing until the limit expires. Verify that the game closes without player input and that Windows blocks a new launch. Record any delay, prompt or continued gameplay after the close request.
3. Record the game, display mode and results for each warning, closure and relaunch separately. If a banner is missing, check the notification center after the run to distinguish a hidden banner from a missing notification.

#### Launcher and streaming test

Use the same child account, one-minute limit and enforcement settings as in the full-screen test. Run each case with a fresh allowance. Keep the game in the foreground through expiry and verify that the warnings appear during play. Blocking the launcher alone fails the test if the child can still play.

1. **Locally installed game launched through Steam.** Include the game executable in the timed rule. Start the game from Steam and verify that foreground play consumes the allowance. At expiry, the game must close without player input. Try starting it again from Steam and directly from its executable. Both attempts must be blocked.
2. **Streamed game.** Start a playable stream in the managed client or browser. Verify that foreground play consumes the allowance. At expiry, the child must lose the stream and game controls on this PC. Try reconnecting to the same session while the block applies. For browser streaming, also verify that an approved school site remains accessible.

Record the launcher or streaming client, game, display mode, warnings, interruption and restart or reconnect results for each case.

#### Register the toast shortcut

For manual registration during diagnostics, run the following in a normal **Windows PowerShell 5.1** (`powershell.exe`) under the child or test account. The script creates or updates the Start menu shortcut for the installed helper and assigns its AppUserModelID. [Microsoft's shortcut setup instructions](https://learn.microsoft.com/en-us/windows/win32/shell/enable-desktop-toast-with-appusermodelid)

```powershell
$appId = 'GoScreenTime.SessionHelper'
$exe = (Get-Item -LiteralPath "$env:ProgramFiles\GoScreenTime\sessionhelper.exe" -ErrorAction Stop).FullName
$link = Join-Path ([Environment]::GetFolderPath('Programs')) 'Go Screen Time.lnk'

if (-not ('GoScreenTimeShortcut' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Runtime.InteropServices.ComTypes;

public static class GoScreenTimeShortcut
{
    [StructLayout(LayoutKind.Sequential, Pack = 4)]
    private struct PropertyKey
    {
        public Guid FormatId;
        public uint PropertyId;
    }

    [StructLayout(LayoutKind.Explicit, Size = 24)]
    private struct PropVariant
    {
        [FieldOffset(0)] public ushort Type;
        [FieldOffset(8)] public IntPtr Value;
    }

    [ComImport, Guid("886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99")]
    [InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IPropertyStore
    {
        void GetCount(out uint count);
        void GetAt(uint index, out PropertyKey key);
        void GetValue(ref PropertyKey key, out PropVariant value);
        void SetValue(ref PropertyKey key, ref PropVariant value);
        void Commit();
    }

    public static void SetAppId(string path, string appId)
    {
        var linkType = Type.GetTypeFromCLSID(new Guid("00021401-0000-0000-C000-000000000046"));
        var link = Activator.CreateInstance(linkType);
        try
        {
            var file = (IPersistFile)link;
            file.Load(path, 2);
            var properties = (IPropertyStore)link;
            var key = new PropertyKey {
                FormatId = new Guid("9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3"),
                PropertyId = 5
            };
            var value = new PropVariant {
                Type = 31,
                Value = Marshal.StringToCoTaskMemUni(appId)
            };
            try
            {
                properties.SetValue(ref key, ref value);
                properties.Commit();
                file.Save(path, true);
            }
            finally { Marshal.FreeCoTaskMem(value.Value); }
        }
        finally { Marshal.ReleaseComObject(link); }
    }
}
'@ -ErrorAction Stop
}

$shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($link)
$shortcut.TargetPath = $exe
$shortcut.Arguments = '-pipe \\.\pipe\go-screen-time-observations'
$shortcut.Save()
[GoScreenTimeShortcut]::SetAppId($link, $appId)
Get-StartApps | Where-Object AppID -eq $appId
```

If Windows has just created the shortcut, repeat `Get-StartApps` after a short delay. For a service with a custom observation pipe, use that pipe in `$shortcut.Arguments`. An administrator can also register the shortcut in the shared Start menu by using `GetFolderPath('CommonPrograms')` and pointing `$exe` to the installed helper. Verify the app ID from the child account before enabling enforcement.

While PowerShell is available in the test account, you can check the shortcut registration independently of the helper by sending a sample toast from Windows PowerShell 5.1. Look for the banner or the entry in `Win+N`.

```powershell
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType=WindowsRuntime] | Out-Null
[Windows.UI.Notifications.ToastNotification, Windows.UI.Notifications, ContentType=WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType=WindowsRuntime] | Out-Null

$xml = [Windows.Data.Xml.Dom.XmlDocument]::new()
$xml.LoadXml('<toast><visual><binding template="ToastGeneric"><text>game.exe</text><text>Noch 23 Sekunden</text></binding></visual></toast>')
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('GoScreenTime.SessionHelper').Show($toast)
```

### Executable launch control

The release requires launch-time enforcement for managed child accounts. The policy must preserve an administrator-controlled Windows baseline for sign-in, the desktop, and sign-out, and allow the installed session helper. Parents manage permitted apps per child. The service uses the child SID to scope launch rules and keeps parent app edits separate from the Windows baseline.

The registered `GoScreenTimePolicy` broker runs as `LocalSystem`. Its local pipe restricts connections to the enrolled `GoScreenTime` service SID and checks that SID in the client's Windows token. The client verifies the broker's registered service process before sending grants.

The broker configuration accepts `exe_enforcement_mode` with a value of `AuditOnly` or `Enabled`. Omitting the setting defaults to `AuditOnly`. The packaged-app collection uses `AuditOnly` in both modes. The broker reads the configuration at startup and applies the configured mode with the next successful grant request.

The broker receives a complete list of approved app IDs for every managed child SID and resolves them against its administrator-controlled configuration. For a known child, the broker logs and omits any app IDs absent from that child's broker configuration. It still applies the current grants for registered apps, including revocations. A list with no registered app IDs retains the Windows baseline for that child. A missing managed child or an unknown child SID rejects the entire request before any Windows policy change.

The broker checks the local and effective AppLocker policies against its journal before opening the pipe. A first start without a journal requires empty local and effective policies. An import records the candidate as pending before modifying Windows. The broker acknowledges the request after verifying the effective policy and saving the confirmed state. On import failure it attempts to restore and verify the previous policy. A failed restoration or a failed journal confirmation after import blocks further imports in that process.

The registered broker's executable enforcement was verified in a Windows 11 VM. With the VM's Windows baseline in place, the managed child could sign in and out and launch `winver.exe` while it was granted. An empty grant list removed that exception and Windows blocked the next launch for the child. An unmanaged administrator could still sign in, launch `winver.exe`, and sign out.

Start the registered observation service with `-enable-launch-broker` to publish launch grants through the broker pipe. Use matching child SIDs and enroll the observation profile's app IDs in the broker configuration. At startup the service queues a list with unrestricted apps only. A confirmed foreground observation from the active console session makes timed apps eligible for launch under their configured rules. When that helper disconnects, the service immediately queues a list that removes its timed grants. The Windows baseline and unrestricted apps remain available. On reconnection, a new observation makes timed apps eligible again using the previously recorded usage.

The service also checks the active console session and recalculates grants every five seconds. A failed transfer is retried on a later update. Windows uses the previously applied policy until the broker completes the next import.

In the Windows 11 VM, `winver.exe` was blocked before the helper connected, allowed after the helper sent an observation, blocked again when the helper was stopped before the limit expired, and allowed after the helper reconnected. A separate time-limit test confirmed that the helper closed the window at the one-minute foreground limit and the broker removed the exception. Windows then blocked a new launch while both services remained running.

#### Close running apps after helper loss

Set `close_helper_path` in the broker configuration to the absolute path of the administrator-installed SessionHelper executable. Include that path in the Windows baseline. Start the registered observation service with both `-enable-launch-broker` and `-enable-helper-loss-close`.

When an active helper disconnects, the observation service starts a five-second recovery timer alongside the launch-grant update. A replacement helper cancels the pending close request after a confirmed observation in the same child account and session. If the timer expires, the observation service sends the child's timed app IDs to the broker. The broker resolves the registered paths, verifies the session token, and starts the one-shot close command under the child's account. The command rechecks each window's process identity before posting `WM_CLOSE`. Applications retain their usual handling of close requests, including save dialogs.

For the VM smoke test, use a fresh database and a five-minute limit for `winver.exe`. Start the monitoring helper as the child, open `winver.exe`, and stop the helper while the dialog is still open. Keep both services running. In the verified run the dialog closed about seven seconds after the helper stopped, and Windows blocked a new launch. The five-second timer controls dispatch of the request. Broker processing, process startup, and the application's response determine when the window closes.

#### Restart the monitoring helper after a disconnect

Set `restart_observation_pipe` in the broker configuration to the same local pipe name used by the observation service and set `close_helper_path` to the installed SessionHelper executable. Start the observation service with `-enable-launch-broker` and `-enable-helper-restart`. Add `-enable-helper-loss-close` to use the five-second close fallback.

After a confirmed monitoring helper disconnects, the observation service requests one restart for that child session. The broker starts the replacement with `-pipe` and `-headless` under the child's Windows account. Helper requests can run during a policy import. Policy imports run one at a time. A confirmed observation from the replacement restores eligibility for timed launch grants and cancels a pending close request for the same child and session.

In the Windows 11 VM, terminating the monitoring helper with `winver.exe` open produced a replacement with a new process ID in the same session. The replacement resumed sending observations before the five-second close deadline, and the window stayed open.

For service diagnostics, add `-service-log "<absolute path>"` to each service's startup arguments and restart the services. Use separate files for the observer and broker in a protected directory writable by the corresponding service account. The observer log shows helper connections, access decisions, and request errors. The broker log shows helper process IDs and start arguments. Match the timestamps to distinguish a connection timeout from a process that started and exited before sending an observation. Logs may contain account SIDs and executable paths. The flag is optional, and the service appends to the selected file without rotating it.

### Broker audit smoke test

Use an isolated Windows 11 VM with a standard local account named `child`, a Hyper-V checkpoint, and empty local and effective AppLocker policies. Run the setup in an elevated PowerShell session inside the VM or through an elevated PowerShell Direct session. Use fresh test service registrations and administrator-controlled file locations. The minimal baseline below is for audit testing only.

Build the executable from the repository root and copy it to `C:\Program Files\GoScreenTime-audit-import-smoke.exe` in the VM.

```powershell
go build -buildvcs=false -o "$env:TEMP\GoScreenTime-audit-import-smoke.exe" ./cmd/screentimed
```

In the VM, create the audit configuration and register the two manual-start test services. Keep the executable, configuration, and journal in a directory that the child cannot modify. Start the Application Identity service for the audit test.

```powershell
$exe = 'C:\Program Files\GoScreenTime-audit-import-smoke.exe'
$config = 'C:\Program Files\GoScreenTime-broker-smoke.json'
$journal = Join-Path 'C:\Program Files' ('GoScreenTime-audit-journal-{0}.json' -f [guid]::NewGuid())
$childSid = (Get-LocalUser -Name 'child' -ErrorAction Stop).SID.Value

@{
    baseline = @('%WINDIR%\explorer.exe')
    children = @(@{
        sid = $childSid
        apps = @(@{
            id = 'winver'
            executable_paths = @(Join-Path $env:WINDIR 'System32\winver.exe')
        })
    })
} | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $config -Encoding ASCII -ErrorAction Stop

$brokerArgs = '"{0}" -launch-broker-config "{1}" -launch-broker-journal "{2}"' -f $exe, $config, $journal
$clientArgs = '"{0}" -launch-probe-service client -launch-probe-grant-child {1}' -f $exe, $childSid
New-Service -Name 'GoScreenTimePolicy' -BinaryPathName $brokerArgs -StartupType Manual -ErrorAction Stop
New-Service -Name 'GoScreenTime' -BinaryPathName $clientArgs -StartupType Manual -ErrorAction Stop
sc.exe config GoScreenTime obj= 'NT AUTHORITY\LocalService'
if ($LASTEXITCODE -ne 0) { throw 'Could not set the test client account' }
sc.exe sidtype GoScreenTime unrestricted
if ($LASTEXITCODE -ne 0) { throw 'Could not enable the test client service SID' }

Start-Service -Name 'AppIDSvc' -ErrorAction Stop
Start-Service -Name 'GoScreenTimePolicy' -ErrorAction Stop
Start-Service -Name 'GoScreenTime' -ErrorAction Stop
```

The test client reaches `Running` after the broker accepts the `winver` grant and explicitly rejects an empty overall grant list that omits the managed child. Read the effective policy to confirm both collections are `AuditOnly` and the child's executable exceptions include `winver.exe`.

```powershell
[xml]$effective = Get-AppLockerPolicy -Effective -Xml
$effective.SelectNodes('/AppLockerPolicy/RuleCollection') |
    Select-Object Type, EnforcementMode
$xpath = "/AppLockerPolicy/RuleCollection[@Type='Exe']/FilePathRule[@UserOrGroupSid='$childSid']/Exceptions/FilePathCondition"
$effective.SelectNodes($xpath) | ForEach-Object { $_.GetAttribute('Path') }
```

Stop the test client before restarting the broker. The broker should return to `Running` with the same journal hash and no pending policy.

```powershell
Stop-Service -Name 'GoScreenTime' -ErrorAction Stop
$before = (Get-FileHash -LiteralPath $journal).Hash
Restart-Service -Name 'GoScreenTimePolicy' -ErrorAction Stop
$before -eq (Get-FileHash -LiteralPath $journal).Hash
$record = Get-Content -LiteralPath $journal -Raw | ConvertFrom-Json
[bool]$record.pending
Get-Service -Name 'GoScreenTime', 'GoScreenTimePolicy'
```

Stop the broker when finished. The audit policy remains installed in Windows. To return the disposable VM to its original state, restore the pre-test checkpoint from the Hyper-V host.

## Parent menu and usage history

Grant parent access only to designated Windows accounts and require the parent password before exposing administrative operations. Store a salted password verifier, rate-limit attempts and expire inactive sessions. Authenticate administrative requests at the service boundary. Enrollment and recovery require a Windows administrator.

Show parents daily totals per child and time-limited entry, with timestamps for recorded usage intervals, breaks, denials, bonus grants and monitoring gaps. Keep data local and define retention and deletion controls before release. Use configured entry IDs for usage records and keep window titles, content, input, raw browsing URLs and plaintext secrets out of logs. Give children access to their own remaining time, the reason for a block and when they can next try the entry.

### Parent service interface

Define parent operations independently of how a client connects. The Windows service authorizes and executes each operation. The local CLI uses the parent named pipe. A future HTTPS endpoint can call the same operations for network clients with its own authentication. The service derives the parent identity from the authenticated connection and authorizes access to the child identified by the request. Pipe authentication uses the Windows peer SID and parent password.

| Planned operation | Request and result |
| --- | --- |
| Read daily or weekly usage | Accept a child ID and a calendar date in `YYYY-MM-DD` format. Interpret the date in the service's policy time zone. Return recorded foreground time in total and per app. Weekly results include seven consecutive days, including days with zero usage. |
| Read rules | Accept a child ID and return the current rules and their revision. |
| Update rules | Accept a child ID, updated rules and the expected revision. Validate the rules and report a conflict if another client has already changed them. |
| Grant bonus time | Accept a child ID, an optional app ID and a duration. Validate and record the grant in the service. |

The weekly usage report uses the shared operation through the existing pipe. The daily CLI invocation remains available. Design and test the HTTPS endpoint separately before enabling network access.

### Planned configuration storage

Use SQLite as the sole source of active child profiles, shared daily budgets, break settings, and app rules. New installations start without default app rules. Parents can add, edit, and delete rules through the parent interface. Routine app edits update the stored rule directly. The decision to retain a separate resettable limit remains open.

Keep the initial parent account SIDs and password verifier in administrator-controlled service configuration so the first parent can sign in. The format of that bootstrap configuration remains open. JSON smoke-test profiles can serve as optional input when setting up a test database. Startup should load the resulting SQLite rules so previously deleted apps stay deleted.

When upgrading an existing installation, transfer the effective child and app rules, including active limit overrides, to SQLite once. Preserve the recorded usage. The current service still requires `-config` and loads the JSON base profile before the SQLite additions and overrides.

### Import existing app rules into SQLite

Run the migration from a Windows PowerShell console with read access to the existing configuration and usage database and write access to the destination. Use a separate destination path for the rule database.

```powershell
.\screentimed.exe migrate-rules `
  -profiles 'C:\Path\To\profiles.json' `
  -broker 'C:\Path\To\broker.json' `
  -usage-db 'C:\Path\To\usage.db' `
  -rules-db 'C:\Path\To\rules.db'
```

The command validates the effective child app rules against the broker enrollments before importing. The snapshot includes stored app rules and applied limit overrides. The source files are read-only during migration. The installed services continue using their existing configuration after the import.

A successful import reports `Rule migration complete.`. Running the command again with the same destination reports `rule database is already initialized` and exits with an error.

Set `rules_db` in `broker.json` to the absolute path of the imported database to load the broker's child accounts, app IDs, and executable paths from SQLite. In this mode, the database supplies the enrollments and the `children` field can be omitted from `broker.json`. The Windows baseline and executable enforcement mode remain in `broker.json`. The broker checks that the database exists and has imported profiles before opening it for updates.

In a Windows 11 VM, the broker removed the `winver.exe` launch exception after the child exhausted the app budget. AppLocker recorded event `8004` for the next launch attempt with executable enforcement enabled. After an app bonus restored the exception, the child could launch `winver.exe` again.

### Load observation rules from the broker

Start the registered observation service with both `-enable-launch-broker` and `-use-broker-rules` to use the imported SQLite rules for time enforcement. At startup, the observation service verifies the broker over the protected named pipe, fetches the child profiles, and validates them before opening its listeners. A failed fetch or invalid profile set stops startup.

The observation configuration still requires a `children` array, which can be empty in this mode. The service uses the broker profiles for child and app rules and continues to read parent access and bonus message settings from `profiles.json`. The usage database stores usage and bonus time. Existing app rules and app limit overrides in the usage database are skipped in this mode. Parents can read rules, view usage, grant bonus time, change an app's time limit, and create, edit, or delete app rules. Resetting app limits is unavailable in this mode.

In a Windows 11 VM with AppLocker in AuditOnly mode, the observation service used a two-minute limit from the broker while its local configuration contained a one-minute limit for `winver.exe`. The service reported the app as blocked after two minutes of foreground use, and the broker removed the launch exception from the effective policy.

Use the existing `-set-app-limit` command with the current revision from `-rules`. The broker saves the new limit in `rules.db`, and the observation service loads the updated rules without a restart. If the revision is stale, read the current rules before submitting a new change.

In the Windows 11 VM, a parent lowered the `winver.exe` limit from two minutes to one minute after the child had already used the app for more than a minute. The helper closed the window, and the broker removed the launch exception from the effective audit policy. The one-minute limit and its revision were still present after both services restarted.

Use `-create-app-rule` with an app definition file and the current revision from `-rules`. The broker validates the app and its executable paths, saves the new profile in `rules.db`, and returns the new revision. The observation service reloads the profile, and the broker can add the executable path to the AppLocker launch exceptions when it receives a grant for the app.

In the Windows 11 VM, a parent added an unrestricted rule for `charmap.exe`. Its path appeared in the child's effective AuditOnly policy while the session helper was connected. Both services kept running during the change. The new rule and revision were still present after both services restarted.

Use `-edit-app-rule` with the existing app ID in the definition file and the current revision from `-rules`. The broker validates and saves the replacement rule. Usage remains associated with the app ID. The observation service sends each child's launch grants with the rule revision used to compute them. A missing or stale revision leaves only the Windows baseline for that child in the generated policy.

For browsers, `-rules` lists configured websites under the browser entry. Changing a website rule changes the child's revision. When editing a browser, omit `websites` to preserve the current list, supply a complete replacement list to change it, or use `"websites": []` to remove all website permissions. Use the [website input format](#website-rules-in-profilesjson) for the definition file. The report includes the child's shared budget in each timed policy, but the input takes that budget from the child profile.

In the Windows 11 VM, a parent replaced the executable path for the `charmap` app with `hostname.exe`. The effective AuditOnly policy removed the old path and added the new one while both service process IDs stayed the same. The replacement path and its revision were still present after both services restarted.

Use `-delete-app-rule` with the app ID and the current revision from `-rules`. The broker removes the rule from `rules.db`, and the observation service reloads the updated profile. Recorded usage remains in `usage.db`.

In the Windows 11 VM, deleting the `charmap` rule removed its executable from the effective AuditOnly launch exceptions while both services kept running. After both services restarted, the rule list still contained only `winver` and returned the same revision as immediately after deletion.

### Parent CLI setup and Windows smoke test

Under the parent Windows account, run `whoami.exe /user` in PowerShell to find the account SID, then run `go run ./cmd/screentime-parent hash-password` from the project directory. Enter the password twice. The command prints the Argon2id verifier to standard output.

In the service profile, keep the existing `children` array and add this top-level property. Use the parent account SID and the complete verifier printed by the command.

```json
"parents": {
  "allowed_sids": ["<parent Windows SID>"],
  "password_verifier": "<complete Argon2id verifier>"
}
```

Restart the registered `GoScreenTime` service after updating its profile. Under the parent account, request a report in a PowerShell terminal. Use the SID from the child profile and a date in the service's local time zone.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -date (Get-Date -Format yyyy-MM-dd)
```

Add `-week` to show seven consecutive days starting with the selected date. Each day shows its total and any recorded app usage. Days without entries show `Total: 0s`. The service interprets the start date in its policy time zone.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -week -date 2026-12-02
```

Use `-rules` with the child SID to print the child's active rules as formatted JSON. The output shows app IDs and executable paths and includes configured breaks and time limits. Omit `-date` and `-week` for this query. Reading the rules leaves the service configuration unchanged.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -rules
```

To add an app, run `-rules` and copy the current `revision`. Save a single app object in `app-rule.json` using UTF-8. Choose a new app ID and replace the example path with an absolute executable path that is unused in the child's profile.

```json
{
  "id": "extra-school-app",
  "executable_paths": ["C:\\Path\\To\\SchoolApp.exe"]
}
```

The example adds an unrestricted app. For a time-limited app, include the `policy` object from the [profile reference](#console-service-configuration). The child must already have a shared daily budget. The optional `app_limit_minutes` becomes the new app's base limit.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -create-app-rule '.\app-rule.json' -revision '<revision from -rules>'
```

The service saves the app in SQLite and returns the updated rules and their revision. A stale revision must be refreshed with `-rules` before retrying. To check persistence, restart the registered service and run `-rules` again. The new app and the revised rule set should still be present.

To edit an app added through the parent CLI, save the full replacement rule as an app object. Keep its existing ID. The file can change its executable paths, weekday and weekend windows, and individual limit. Omit `policy` to make the app unrestricted. Obtain the current revision with `-rules`.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -edit-app-rule '.\app-rule.json' -revision '<revision from -rules>'
```

The service saves the replacement rule and removes any previous individual limit override in the same SQLite transaction. The submitted limit becomes the app's base limit. Recorded usage remains associated with the app ID.

To delete an app added through the parent CLI, run `-rules` and use the current revision with the app ID.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -delete-app-rule -app '<app ID>' -revision '<revision from -rules>'
```

The service deletes the stored rule and any individual limit override for that app, then returns the remaining rules and their revision. Recorded usage remains available. Apps defined in the JSON base profile are managed through that file.

To change the daily limit of an app with an existing time policy, first run `-rules` and copy the current `revision` value. Then specify the app ID, the new limit in whole minutes, and that revision.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -set-app-limit -app writer-smoke -minutes 15 -revision '<revision from -rules>'
```

The service saves the override in SQLite and returns the updated rules and their revision. The override takes effect on subsequent observations and survives a service restart. A limit of zero minutes is valid. If the rules changed after the revision was read, the update returns a conflict. Run `-rules` again and review the current limits before resubmitting. The JSON profile remains the base configuration.

Run `-reset-app-limit` with the app ID and current revision to restore the limit from the JSON profile. Omit `-minutes` for this operation.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -reset-app-limit -app writer-smoke -revision '<revision from -rules>'
```

The service deletes the saved override and returns the restored rules. If the JSON profile defines no individual app limit, the app uses the shared daily budget and its other configured time rules. Previously recorded usage is retained.

Use `-grant-bonus` to add whole minutes for the current day in the service's policy time zone. Omit `-app` to credit the shared daily budget. Include the ID of a time-limited app to credit that app. The command confirms a successful grant.

```powershell
go run ./cmd/screentime-parent -child '<child Windows SID>' -grant-bonus -minutes 5
go run ./cmd/screentime-parent -child '<child Windows SID>' -grant-bonus -app writer-smoke -minutes 5
```

For a live test of an app grant, let a disposable app reach its individual limit during an allowed window, with shared time still available and no active break. Give that app one bonus minute and reopen it. The app should remain usable until the additional foreground time runs out.

The client verifies the running service before prompting for the password. The default parent pipe is `\\.\pipe\go-screen-time-observations-parent`. If the service uses a custom observation pipe, add `-pipe` to the client command and use the service's pipe name with `-parent` appended.

### Offline bonus file smoke test

Use the registered `GoScreenTime` service and a standard child account. Choose a time-limited app with an allowed usage window and enough shared time to exercise its individual limit. This test uses one app-specific minute and a fresh message that expires after 30 minutes.

Build the service and helper from the repository root in Git Bash. Install or update them using the [Windows service instructions](#install-and-run-the-windows-service). In administrator PowerShell, inspect the registered paths and confirm the service runs as `NT AUTHORITY\LocalService`.

```powershell
Get-CimInstance Win32_Service -Filter "Name='GoScreenTime'" |
    Format-List State, StartName, PathName
```

#### Generate disposable keys

On the issuing PC, open PowerShell in the repository root. Run the following commands, then save the generator as `generate.go` in `$keys`. It uses the same OpenPGP profile as the application and creates four test key files. Use the generator once per directory. The private keys are unencrypted test keys. Keep the directory out of the repository, shared folders and cloud sync.

```powershell
$keys = Join-Path $env:LOCALAPPDATA 'GoScreenTimeBonusSmoke'
New-Item -ItemType Directory -Path $keys -ErrorAction Stop | Out-Null
```

```go
package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/ProtonMail/gopenpgp/v3/profile"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("supply the test key directory")
	}
	pgp := crypto.PGPWithProfile(profile.RFC9580())
	for _, name := range []string{"pc", "parent"} {
		private, err := pgp.KeyGeneration().AddUserId(name, name+"@example.invalid").New().GenerateKey()
		if err != nil {
			log.Fatal(err)
		}
		public, err := private.ToPublic()
		if err != nil {
			log.Fatal(err)
		}
		writeKey(filepath.Join(os.Args[1], name+".asc"), private)
		writeKey(filepath.Join(os.Args[1], name+".pub.asc"), public)
	}
}

func writeKey(path string, key *crypto.Key) {
	armored, err := key.Armor()
	if err != nil {
		log.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	_, writeErr := file.WriteString(armored)
	closeErr := file.Close()
	if writeErr != nil {
		log.Fatal(writeErr)
	}
	if closeErr != nil {
		log.Fatal(closeErr)
	}
}
```

```powershell
go run (Join-Path $keys 'generate.go') $keys
if ($LASTEXITCODE -ne 0) { throw 'Test key generation failed.' }
```

#### Configure the target PC

In administrator PowerShell, set `$config` to the registered `-config` path and `$keys` to the absolute path where the test keys are available. With a separate administrator account, `$env:LOCALAPPDATA` points to the administrator's profile, so use the absolute path printed by `$keys` in the issuing shell. For a separate target PC, transfer `pc.asc` securely and bring `parent.pub.asc`. The issuer uses `pc.pub.asc` and keeps `parent.asc` private. Keep the service's key files beside the configuration in an administrator-controlled directory readable by `LocalService`. Confirm that standard users have no access to the private key.

```powershell
$config = Join-Path $env:ProgramData 'GoScreenTime\profiles.json'
$configDir = Split-Path -Parent $config
icacls.exe $configDir
```

For a fresh bonus configuration, back up the active profile and copy the two service-side keys. The following block stops if one of the destination names already exists.

```powershell
foreach ($name in 'pc.asc', 'parent.pub.asc') {
    if (Test-Path -LiteralPath (Join-Path $configDir $name)) {
        throw "A key file already exists in the service directory ($name)."
    }
}
$profileBackup = "$config.before-bonus-$(Get-Date -Format 'yyyyMMdd-HHmmss').bak"
Copy-Item -LiteralPath $config -Destination $profileBackup -ErrorAction Stop
foreach ($name in 'pc.asc', 'parent.pub.asc') {
    Copy-Item -LiteralPath (Join-Path $keys $name) -Destination (Join-Path $configDir $name) -ErrorAction Stop
}
```

Add this top-level property to the active JSON profile, keeping its existing `children` and any `parents` configuration. Relative key paths are resolved from the directory containing the profile.

```json
"bonus": {
  "pc_id": "family-pc-smoke",
  "pc_private_key_file": "pc.asc",
  "trusted_parent_key_files": ["parent.pub.asc"]
}
```

Stop the interactive helper with `Ctrl+C` before restarting the service. In administrator PowerShell, run `Restart-Service -Name GoScreenTime -ErrorAction Stop` and confirm `Get-Service -Name GoScreenTime` reports `Running`. Start the interactive helper again in the child account as described in the installation instructions.

#### Issue and redeem the file

In PowerShell on the issuing PC, set `$childSid` to the SID from the child's `whoami /user` output and `$appId` to the app ID in the active rules. Run from the repository root. Use a fresh output filename if the earlier file already exists.

```powershell
$childSid = '<child Windows SID>'
$appId = 'writer-smoke'
$bonusFile = Join-Path $keys 'writer-smoke.gstbonus'
$issueArgs = @(
    '-pc-key', (Join-Path $keys 'pc.pub.asc'),
    '-parent-key', (Join-Path $keys 'parent.asc'),
    '-pc', 'family-pc-smoke', '-child', $childSid, '-app', $appId,
    '-minutes', '1', '-valid-for', '30m', '-out', $bonusFile
)
go run ./cmd/screentime-parent issue-bonus @issueArgs
if ($LASTEXITCODE -ne 0) { throw 'Bonus issuance failed.' }
```

To issue files from a PC without Go installed, build the executable in Git Bash with `go build -o ./screentime-parent.exe ./cmd/screentime-parent` and copy it to the issuing PC. In PowerShell, set `$keys` to the issuer's private key directory and use the same arguments with `& .\screentime-parent.exe issue-bonus @issueArgs`. The issuing PC needs the public PC key and the private parent key. It can issue the file without a running GoScreenTime service.

Transfer only the `.gstbonus` file to the child, for example as a messenger file attachment. Save it in the child's Downloads directory. With the interactive helper running, let the app exhaust its individual limit. In a separate normal PowerShell terminal in the child account, run:

```powershell
$helper = Join-Path $env:ProgramFiles 'GoScreenTime\sessionhelper.exe'
$bonusFile = Join-Path $env:USERPROFILE 'Downloads\writer-smoke.gstbonus'
& $helper redeem-bonus $bonusFile
```

Expect `Bonus redeemed.` and exit code `0`. The app should reopen and run until the additional minute of foreground use runs out. Run the same command again before the message expires. Expect `bonus was not redeemed` and a nonzero exit code. Restart the service, relaunch the interactive helper and repeat the same command before expiry to verify that SQLite retains the rejection across restart. Keep the same database throughout the test. For a custom service pipe, pass `-pipe '<pipe name>'` before `$bonusFile`.

To revert the test configuration, restore the saved profile and restart the service. Any bonus already credited remains in the SQLite database. Remove disposable private key files from the issuer and target PC when the test is finished.

#### Test opening a bonus file from File Explorer

Run the following in a normal PowerShell window under the test child account. The registration applies to the current account. Use the installed helper and the default observation pipe for this test.

```powershell
$helper = Join-Path $env:ProgramFiles 'GoScreenTime\sessionhelper.exe'
$classes = 'HKCU:\Software\Classes'
$extensionKey = Join-Path $classes '.gstbonus'
$progId = 'GoScreenTime.BonusFile.SmokeTest'
$progKey = Join-Path $classes $progId
$commandKey = Join-Path $progKey 'shell\open\command'

Get-Item -LiteralPath $helper -ErrorAction Stop | Out-Null
if ((Test-Path -LiteralPath $extensionKey) -or (Test-Path -LiteralPath $progKey)) {
    throw 'A bonus file association already exists for this account.'
}
New-Item -Path $commandKey -Force -ErrorAction Stop | Out-Null
Set-Item -LiteralPath $progKey -Value 'GoScreenTime bonus file' -ErrorAction Stop
Set-Item -LiteralPath $commandKey -Value ('"{0}" redeem-bonus-dialog "%1"' -f $helper) -ErrorAction Stop
New-Item -Path $extensionKey -Value $progId -ErrorAction Stop | Out-Null

if (-not ('GoScreenTimeSmoke.Shell' -as [type])) {
    Add-Type -Namespace GoScreenTimeSmoke -Name Shell -MemberDefinition @'
[System.Runtime.InteropServices.DllImport("shell32.dll")]
public static extern void SHChangeNotify(int eventId, uint flags, System.IntPtr item1, System.IntPtr item2);
'@
}
[GoScreenTimeSmoke.Shell]::SHChangeNotify(0x08000000, 0, [IntPtr]::Zero, [IntPtr]::Zero)
```

With `GoScreenTime` and the interactive monitor running, exhaust the app's individual limit. Download a fresh `.gstbonus` file for that app, save it with a name containing a space such as `Writer Bonus.gstbonus`, and double-click it in File Explorer. Confirm that the result dialog stays visible until dismissed. Verify success by reopening the app and checking that it can use the additional foreground time. Double-click the same file again and check that the dialog reports the rejection.

After the test, run the following in the same child PowerShell window. This removes the test command and clears the extension's default value if it still points to the test registration.

```powershell
$extension = Get-Item -LiteralPath $extensionKey -ErrorAction SilentlyContinue
if ($null -ne $extension -and $extension.GetValue('') -eq $progId) {
    $extension.DeleteValue('', $false)
    if ($extension.ValueCount -eq 0 -and $extension.SubKeyCount -eq 0) {
        Remove-Item -LiteralPath $extensionKey -ErrorAction Stop
    }
}
if (Test-Path -LiteralPath $progKey) {
    Remove-Item -LiteralPath $progKey -Recurse -ErrorAction Stop
}
[GoScreenTimeSmoke.Shell]::SHChangeNotify(0x08000000, 0, [IntPtr]::Zero, [IntPtr]::Zero)
```

#### Closing an app with unsaved changes

When a time limit is enforced, the session helper sends a normal window close request so the app can offer to save unsaved work. The helper keeps the original close target while it remains open and defers requests if another window in the same process is in the foreground. After an observed dialog closes and the original window is ready again, the helper waits ten seconds before retrying. Repeatedly canceling the app's close request can keep the current window open.

New process launches after expiry require a time-aware launch policy. Opening a document in an existing process remains subject to foreground enforcement.

## Acceptance criteria

| Scenario | Expected outcome |
| --- | --- |
| Try an unlisted executable or website as a child | The executable cannot launch or the website cannot open, even when media time is available. The desktop and approved entries remain usable. |
| Use a time-limited app or website during an allowed period | Only foreground use updates the individual total and shared total, once per interval. |
| Exhaust an individual cap while shared time remains | The affected app or page is blocked, including subsequent attempts. Other eligible entries remain usable. |
| Exhaust the shared budget or reach the schedule end | With the shared budget exhausted, only unrestricted entries and apps with eligible app-specific bonus time remain available. At the end of a schedule window, affected apps close and affected tabs show a block page. |
| Run through a break threshold across an app and a website | Time-limited apps and websites are blocked for the configured break. Unrestricted entries stay available. A full break restores access when the other rules permit it. |
| Grant minutes in the parent menu | The selected child receives the chosen minutes immediately in the shared budget or for the selected app. Hours and break rules still apply. |
| Redeem an encrypted message from either parent | The intended child can redeem a valid message on the target PC offline. Messages for another PC or account, expired or altered messages, and messages with an unregistered signer yield no grant. |
| Replay a grant after redemption | Repeated and concurrent submissions, including a re-encrypted copy or a submission after restart, yield no additional time for the same grant ID. |
| Switch between two child accounts | Each account sees its own totals and grants. The inactive session accrues no time. |
| Cross midnight, a weekday/weekend boundary or a daylight-saving transition | Daily totals are attributed to the correct local date, the new allowance applies and elapsed usage is counted once. |
| Lock, sleep, restart or lose the session helper | Charges stop during unobserved periods. Previously committed totals and grants survive, and monitoring gaps are visible. |
| Run a similarly named executable or the same app under a different account | Enforcement acts only on the configured executable for the child covered by the rule. |
| Attempt a policy change from a child session or without the parent password | The service denies the operation and policy remains intact. |

Cover the policy rules with deterministic Go tests using controlled timestamps. Verify Windows integration separately with standard child accounts and disposable desktop programs, including launch and relaunch, account switching, lock, sleep and restart. Verify each supported game against the closure behavior before publishing a compatibility claim.
