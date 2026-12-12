import AppKit
import IOKit.pwr_mgt
import IOKit.ps
import SwiftUI

// macOS releases process-owned assertions on exit. This assertion permits display sleep.
final class IdleSleepAssertion {
    private var id: IOPMAssertionID = 0

    func enable() throws {
        guard id == 0 else { return }
        var next: IOPMAssertionID = 0
        let status = IOPMAssertionCreateWithName(kIOPMAssertionTypePreventUserIdleSystemSleep as CFString,
                                                 IOPMAssertionLevel(kIOPMAssertionLevelOn),
                                                 "RelayPool is keeping this Mac available for inference" as CFString, &next)
        guard status == kIOReturnSuccess else { throw LocalError.message("macOS declined the idle-sleep assertion (\(status)).") }
        id = next
    }

    func disable() throws {
        guard id != 0 else { return }
        let status = IOPMAssertionRelease(id)
        guard status == kIOReturnSuccess else { throw LocalError.message("Could not release the idle-sleep assertion (\(status)).") }
        id = 0
    }

    deinit { try? disable() }
}

enum LidSession {
    static let ownerFile = "/var/run/app.relaypool.lid-owner"
    static let lockFile = "/var/run/app.relaypool.lid-lock"

    // Only this fixed program and numeric process IDs run with administrator privileges.
    // Keep the executable paths absolute and the lock and owner record in a root-owned directory.
    static let guardScript = #"""
    set -eu
    export LC_ALL=C
    owner=/var/run/app.relaypool.lid-owner
    pmset=/usr/bin/pmset
    umask 022
    alive() {
        parent=$(/bin/ps -p "$2" -o ppid=) || return 1
        [ "$((parent))" = "$1" ]
    }
    sleep_state() {
        output=$("$pmset" -g) || return 1
        /usr/bin/awk '/^System-wide power settings:/{seen=1} $1=="SleepDisabled"{value=$2} END {if (!seen) exit 1; print value+0}' <<SETTINGS
    $output
    SETTINGS
    }
    power_source() {
        output=$("$pmset" -g batt) || return 1
        case "$output" in
            *"'AC Power'"*) echo ac ;;
            *"'Battery Power'"*) echo battery ;;
            *"'UPS Power'"*) echo ups ;;
            *) echo unknown ;;
        esac
    }
    alive "$1" "$2" || exit 0
    previous=$(power_source)
    [ "$(sleep_state)" = 0 ] || { echo "Another setting already disables system sleep." >&2; exit 1; }
    restore() {
        "$pmset" -a disablesleep 0 || { echo "System sleep needs to be restored." >&2; exit 1; }
        [ "$(sleep_state)" = 0 ] || { echo "System sleep needs to be restored." >&2; exit 1; }
        /bin/rm -f "$owner"
    }
    trap restore EXIT
    trap 'exit 0' HUP INT TERM
    "$pmset" -a disablesleep 1
    [ "$(sleep_state)" = 1 ] || { echo "macOS did not enable closed-lid operation." >&2; exit 1; }
    printf '%s:%s\n' "$1" "$2" > "$owner"
    while alive "$1" "$2"; do
        /bin/sleep 2
        alive "$1" "$2" || break
        source=$(power_source)
        if [ "$source" != "$previous" ]; then
            "$pmset" -a disablesleep 1
            previous=$source
        fi
        [ "$(sleep_state)" = 1 ] || { echo "The system sleep setting changed during this session." >&2; exit 1; }
    done
    """#

    private static func quote(_ text: String) -> String { "'" + text.replacingOccurrences(of: "'", with: "'\\''") + "'" }

    static func command(parent: Int32, lease: Int32) -> String {
        "/usr/bin/lockf -ks -t 0 " + lockFile + " /bin/sh -c " + quote(guardScript) + " relaypool " + String(parent) + " " + String(lease)
    }

    static func property(_ key: String) -> Bool? {
        let entry = IOServiceGetMatchingService(kIOMainPortDefault, IOServiceMatching("IOPMrootDomain"))
        guard entry != 0 else { return nil }
        defer { IOObjectRelease(entry) }
        return IORegistryEntryCreateCFProperty(entry, key as CFString, kCFAllocatorDefault, 0)?.takeRetainedValue() as? Bool
    }

    static var lowBattery: Bool {
        guard let info = IOPSCopyPowerSourcesInfo()?.takeRetainedValue(),
              let sources = IOPSCopyPowerSourcesList(info)?.takeRetainedValue() as? [CFTypeRef] else { return false }
        for source in sources {
            guard let ps = IOPSGetPowerSourceDescription(info, source)?.takeUnretainedValue() as? [String: Any],
                  ps[kIOPSTypeKey] as? String == kIOPSInternalBatteryType,
                  ps[kIOPSPowerSourceStateKey] as? String == kIOPSBatteryPowerValue,
                  let level = ps[kIOPSCurrentCapacityKey] as? Int,
                  let max = ps[kIOPSMaxCapacityKey] as? Int, max > 0 else { continue }
            if 100 * level <= 15 * max { return true }
        }
        return false
    }
}

@MainActor
final class WakeController: ObservableObject {
    enum LidState { case off, authorizing, on, stopping, external, unknown }

    @Published private(set) var idle = false
    @Published private(set) var lid: LidState = .off
    @Published private(set) var message: String?
    let portable = LidSession.property("AppleClamshellState") != nil
    private let assertion = IdleSleepAssertion()
    private var lease: Process?
    private var lifetime: Pipe?
    private var admin: Process?
    private var timer: Timer?
    private var stopping = false
    private var recovery = false
    private let recoveryKey = "relaypool.lidSessionMayNeedRestore"
    var canRestore: Bool { lid == .external && UserDefaults.standard.bool(forKey: recoveryKey) }

    func start() {
        guard timer == nil else { return }
        refresh()
        timer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh() }
        }
    }

    func stop() {
        timer?.invalidate()
        timer = nil
        try? assertion.disable()
        idle = false
        closeLease()
    }

    func setIdle(_ on: Bool) {
        do {
            if on { try assertion.enable() } else { try assertion.disable() }
            idle = on
            message = nil
        } catch { message = error.localizedDescription }
    }

    private func closeLease() {
        // The child's stdin closes on a normal quit or a crash. The privileged
        // guard also checks its parent PID, covering inherited file descriptors.
        try? lifetime?.fileHandleForWriting.close()
        lifetime = nil
    }

    private var protectionReason: String? {
        if [.serious, .critical].contains(ProcessInfo.processInfo.thermalState) { return "Closed-lid mode stopped because of thermal pressure." }
        if LidSession.lowBattery { return "Closed-lid mode stopped at 15% battery." }
        return nil
    }

    private func refresh() {
        let disabled = LidSession.property("SleepDisabled")
        if admin != nil {
            if !stopping && !recovery, let reason = protectionReason {
                message = reason
                stopping = true
                closeLease()
            }
            if stopping || recovery { lid = .stopping; return }
            let owner = (try? String(contentsOfFile: LidSession.ownerFile, encoding: .utf8))?.trimmingCharacters(in: .whitespacesAndNewlines)
            let expected = lease.map { "\(ProcessInfo.processInfo.processIdentifier):\($0.processIdentifier)" }
            if disabled == true, expected != nil, owner == expected {
                lid = .on
                UserDefaults.standard.set(true, forKey: recoveryKey)
            } else { lid = .authorizing }
        } else {
            switch disabled {
            case true: lid = .external
            case false:
                lid = .off
                UserDefaults.standard.removeObject(forKey: recoveryKey)
            default: lid = .unknown
            }
        }
    }

    private func launchAdmin(command: String, prompt: String) throws {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/osascript")
        process.arguments = ["-e", "on run argv\n with timeout of 31536000 seconds\n do shell script (item 1 of argv) with prompt (item 2 of argv) with administrator privileges\n end timeout\nend run", command, prompt]
        process.standardOutput = FileHandle.nullDevice
        let errors = Pipe()
        process.standardError = errors
        process.terminationHandler = { [weak self] ended in
            let data = errors.fileHandleForReading.readDataToEndOfFile()
            let detail = String(decoding: data, as: UTF8.self)
            Task { @MainActor in
                guard let self, self.admin === ended else { return }
                if ended.terminationStatus != 0 && !self.stopping {
                    self.message = detail.contains("-128") ? "Administrator approval was cancelled." : "macOS could not change the sleep setting. Check administrator access and other keep-awake utilities."
                }
                self.admin = nil
                self.closeLease()
                self.lease = nil
                self.stopping = false
                self.recovery = false
                self.refresh()
            }
        }
        admin = process
        do { try process.run() } catch { admin = nil; throw error }
    }

    func setLid(_ on: Bool) {
        if !on {
            guard admin != nil else { return }
            stopping = true
            closeLease()
            refresh()
            return
        }
        refresh()
        guard portable, lid == .off else { return }
        if let reason = protectionReason { message = reason; return }
        message = nil
        do {
            let child = Process(), pipe = Pipe()
            child.executableURL = URL(fileURLWithPath: "/bin/cat")
            child.standardInput = pipe
            child.standardOutput = FileHandle.nullDevice
            child.standardError = FileHandle.nullDevice
            try child.run()
            lease = child
            lifetime = pipe
            try launchAdmin(command: LidSession.command(parent: ProcessInfo.processInfo.processIdentifier, lease: child.processIdentifier),
                            prompt: "RelayPool will temporarily disable system sleep so inference can continue with the lid closed. Turn it off or quit RelayPool to restore normal sleep.")
            refresh()
        } catch {
            closeLease()
            lease = nil
            message = error.localizedDescription
            refresh()
        }
    }

    func restoreAfterInterruption() {
        guard canRestore, admin == nil else { return }
        recovery = true
        message = nil
        do {
            try launchAdmin(command: "/usr/bin/lockf -ks -t 0 " + LidSession.lockFile + " /usr/bin/pmset -a disablesleep 0",
                            prompt: "Restore normal macOS system sleep after an interrupted RelayPool closed-lid session.")
            refresh()
        } catch { recovery = false; message = error.localizedDescription; refresh() }
    }
}

struct KeepAwakeControls: View {
    @ObservedObject var wake: WakeController
    var compact = false

    var body: some View {
        VStack(alignment: .leading, spacing: compact ? 6 : 10) {
            Toggle(isOn: Binding(get: { wake.idle || wake.lid == .on }, set: wake.setIdle)) {
                Label("Prevent idle sleep", systemImage: "sun.max").frame(maxWidth: .infinity, alignment: .leading)
            }
                .disabled(wake.lid == .on)
                .help("Prevent idle system sleep while RelayPool runs. The display can turn off.")
            if wake.portable {
                Toggle(isOn: Binding(get: { wake.lid == .on || wake.lid == .external }, set: wake.setLid)) {
                    Label("Keep awake with lid closed", systemImage: "laptopcomputer")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                    .disabled([.authorizing, .stopping, .external, .unknown].contains(wake.lid))
                Group {
                    switch wake.lid {
                    case .authorizing: Text("Waiting for administrator approval or system confirmation…")
                    case .stopping: Text("Restoring normal sleep…")
                    case .external: Text("System sleep is disabled outside this session.")
                    case .unknown: Text("macOS sleep status is unavailable.")
                    case .off: if !compact { Text("Closed-lid mode temporarily disables system sleep, including manual sleep. Requires administrator approval.") }
                    case .on: Text("Closed-lid session active. Turn off or quit to restore system sleep.")
                    }
                }.font(.caption).foregroundStyle(.secondary)
                if wake.canRestore { Button("Restore normal sleep", action: wake.restoreAfterInterruption) }
            }
            if let message = wake.message { Text(message).font(.caption).foregroundStyle(Ink.warning) }
        }.toggleStyle(.switch).controlSize(compact ? .small : .regular)
    }
}
