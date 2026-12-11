import XCTest
@testable import RelayPoolMenu

final class KeepAwakeTests: XCTestCase {
    func testIdleAssertionCanBeAcquiredAndReleasedTwice() throws {
        let assertion = IdleSleepAssertion()
        try assertion.enable()
        try assertion.enable()
        try assertion.disable()
        try assertion.disable()
    }

    func testClosedLidGuardRestoresOnlyItsOwnSetting() throws {
        // Exercise the production guard with an isolated power preference.
        let fm = FileManager.default
        let dir = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try fm.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? fm.removeItem(at: dir) }
        let state = dir.appendingPathComponent("state")
        let owner = dir.appendingPathComponent("owner")
        let source = dir.appendingPathComponent("source")
        try "AC Power".write(to: source, atomically: true, encoding: .utf8)
        let tool = dir.appendingPathComponent("pmset")
        let stub = """
        #!/bin/sh
        if [ "$1 $2" = "-g batt" ]; then
          echo "Now drawing from '$(cat '\(source.path)')'"
        elif [ "$1" = "-g" ]; then
          echo "System-wide power settings:"
          echo " SleepDisabled $(cat '\(state.path)')"
        elif [ "$1 $2" = "-a disablesleep" ]; then
          echo "$3" > '\(state.path)'
        else
          exit 2
        fi
        """
        try stub.write(to: tool, atomically: true, encoding: .utf8)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: tool.path)
        let script = LidSession.guardScript
            .replacingOccurrences(of: "/usr/bin/pmset", with: tool.path)
            .replacingOccurrences(of: LidSession.ownerFile, with: owner.path)
        let lease = Process(), pipe = Pipe()
        lease.executableURL = URL(fileURLWithPath: "/bin/cat")
        lease.standardInput = pipe
        try lease.run()
        defer { try? pipe.fileHandleForWriting.close() }
        func runGuard() throws -> Process {
            let process = Process()
            process.executableURL = URL(fileURLWithPath: "/bin/sh")
            process.arguments = ["-c",script,"test",String(ProcessInfo.processInfo.processIdentifier),String(lease.processIdentifier)]
            process.standardError = FileHandle.nullDevice
            try process.run()
            return process
        }
        try "1".write(to: state, atomically: true, encoding: .utf8)
        let existing = try runGuard()
        existing.waitUntilExit()
        XCTAssertNotEqual(existing.terminationStatus, 0)
        XCTAssertEqual(try String(contentsOf: state, encoding: .utf8), "1")
        XCTAssertFalse(fm.fileExists(atPath: owner.path))

        try "0".write(to: state, atomically: true, encoding: .utf8)
        let session = try runGuard()
        let end = Date().addingTimeInterval(4)
        while !fm.fileExists(atPath: owner.path), session.isRunning, Date() < end { Thread.sleep(forTimeInterval: 0.025) }
        XCTAssertTrue(fm.fileExists(atPath: owner.path))
        XCTAssertEqual(try String(contentsOf: state, encoding: .utf8), "1\n")
        // macOS can reset closed-lid behaviour on a charger transition.
        try "Battery Power".write(to: source, atomically: true, encoding: .utf8)
        try "0".write(to: state, atomically: true, encoding: .utf8)
        let changed = Date().addingTimeInterval(4)
        while (try? String(contentsOf: state, encoding: .utf8)) != "1\n", session.isRunning, Date() < changed {
            Thread.sleep(forTimeInterval: 0.025)
        }
        XCTAssertEqual(try String(contentsOf: state, encoding: .utf8), "1\n")
        try pipe.fileHandleForWriting.close()
        lease.waitUntilExit()
        session.waitUntilExit()
        XCTAssertEqual(session.terminationStatus, 0)
        XCTAssertEqual(try String(contentsOf: state, encoding: .utf8), "0\n")
        XCTAssertFalse(fm.fileExists(atPath: owner.path))
        let lateApproval = try runGuard()
        lateApproval.waitUntilExit()
        XCTAssertEqual(try String(contentsOf: state, encoding: .utf8), "0\n")
    }
}
