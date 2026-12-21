import XCTest
@testable import BasetenSwitch

final class CodexSessionTests: XCTestCase {
    @MainActor
    func testLaunchUsesChosenFolderAndProfileWithoutRunningFolderText() async throws {
        let files = FileManager.default
        let tools = files.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let folder = tools.appendingPathComponent(".a 'quoted' folder \n$(false) \"& café")
        try files.createDirectory(at: folder, withIntermediateDirectories: true)
        defer { try? files.removeItem(at: tools) }
        try Data().write(to: folder.appendingPathComponent("project-marker"))
        let fake = tools.appendingPathComponent("codex")
        let check = """
        #!/bin/sh
        [ "$CODEX_HOME" = "$EXPECTED_HOME" ] && [ -f project-marker ] && [ "$#" -eq 2 ] && [ "$1" = --profile ] && [ "$2" = baseten ]
        """
        try Data(check.utf8).write(to: fake)
        try files.setAttributes([.posixPermissions: 0o700], ofItemAtPath: fake.path)

        var opened = false
        try await CodexSession.launch(in: folder, validateProfile: { true }) { file in
            opened = true
            XCTAssertEqual(file.pathExtension, "command")
            let attributes = try files.attributesOfItem(atPath: file.path)
            XCTAssertEqual(attributes[.posixPermissions] as? Int, 0o700)
            let process = Process()
            process.executableURL = file
            process.environment = [
                "PATH": tools.path, "CODEX_HOME": tools.path,
                "EXPECTED_HOME": NSHomeDirectory() + "/.codex"
            ]
            let done = expectation(description: "Session command exited")
            process.terminationHandler = { _ in done.fulfill() }
            try process.run()
            await fulfillment(of: [done], timeout: 5)
            if process.isRunning {
                process.terminate()
                return
            }
            XCTAssertEqual(process.terminationStatus, 0)
            XCTAssertFalse(files.fileExists(atPath: file.path))
        }
        XCTAssertTrue(opened)
    }

    @MainActor
    func testStaleProfileDoesNotOpenTerminal() async throws {
        do {
            try await CodexSession.launch(
                in: FileManager.default.temporaryDirectory,
                validateProfile: { false }
            ) { _ in XCTFail("Unexpected open") }
            XCTFail("Expected stale profile to stop launch")
        } catch CodexSession.LaunchError.profileChanged {}
    }

    @MainActor
    func testFailedOpenRemovesCommand() async {
        var command: URL?
        do {
            try await CodexSession.launch(in: FileManager.default.temporaryDirectory, validateProfile: { true }) { file in
                command = file
                throw CocoaError(.fileReadUnknown)
            }
            XCTFail("Expected opening Terminal to fail")
        } catch {
            guard let command else { return XCTFail("Expected the opener to receive a command") }
            XCTAssertFalse(FileManager.default.fileExists(atPath: command.path))
        }
    }

    @MainActor
    func testMissingFolderDoesNotOpenTerminal() async {
        let missing = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        do {
            try await CodexSession.launch(in: missing, validateProfile: { true }) { _ in XCTFail("Unexpected open") }
            XCTFail("Expected a missing folder error")
        } catch {}
    }
}
