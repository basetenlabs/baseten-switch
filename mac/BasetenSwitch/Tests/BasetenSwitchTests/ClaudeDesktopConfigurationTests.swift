import Foundation
import XCTest
@testable import BasetenSwitch

final class ClaudeDesktopConfigurationTests: XCTestCase {
    private let connection = ClaudeDesktopConnectionSettings(baseURL: "http://127.0.0.1:45274", apiKey: "baseten-switch-local")
    private let version = "3.6556.1"
    private var directory: URL!
    private var support: URL { directory.appendingPathComponent("Application Support") }
    private var policy: URL { directory.appendingPathComponent("Managed Preferences") }
    private var root: URL { support.appendingPathComponent("Claude-3p") }
    private var library: URL { root.appendingPathComponent("configLibrary") }
    private var state: URL { support.appendingPathComponent("Baseten Switch/Claude Desktop Setup") }
    private let defaultID = "11111111-1111-4111-8111-111111111111"
    private let fm = FileManager.default

    override func setUpWithError() throws {
        directory = URL(fileURLWithPath: "/private/tmp/\(UUID().uuidString)", isDirectory: true)
        try fm.createDirectory(at: directory, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws {
        guard UUID(uuidString: directory.lastPathComponent) != nil,
              directory.deletingLastPathComponent().path == "/private/tmp" else {
            return XCTFail("Refusing cleanup outside the unique test directory")
        }
        try fm.removeItem(at: directory)
    }

    private func store(name: String = "Baseten Switch") -> ClaudeDesktopConfigurationStore {
        ClaudeDesktopConfigurationStore(applicationSupportURL: support, managedPreferencesURL: policy,
                                        username: "test-user", configurationName: name)
    }

    private func write(_ object: Any, to url: URL, mode: Int = 0o600) throws {
        try fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try JSONSerialization.data(withJSONObject: object, options: [.sortedKeys]).write(to: url)
        try fm.setAttributes([.posixPermissions: mode], ofItemAtPath: url.path)
    }

    private func read(_ url: URL) throws -> [String: Any] {
        try XCTUnwrap(JSONSerialization.jsonObject(with: Data(contentsOf: url)) as? [String: Any])
    }

    private func seed() throws {
        try write(["inferenceProvider": "firstParty", "extra": ["keep": true]], to: library.appendingPathComponent("\(defaultID).json"))
        try write(["appliedId": defaultID, "entries": [["id": defaultID, "name": "Default"]], "extra": "preserved"],
                  to: library.appendingPathComponent("_meta.json"), mode: 0o640)
        try write(["deploymentMode": "consumer", "preferences": ["theme": "dark"]],
                  to: root.appendingPathComponent("claude_desktop_config.json"), mode: 0o640)
    }

    func testGeneratedConfigurationUsesOnlyLocalPlaceholderAndDiscovery() throws {
        let data = try connection.configurationData()
        let config = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(config.count, 7)
        XCTAssertEqual(config["inferenceProvider"] as? String, "gateway")
        XCTAssertEqual(config["inferenceCredentialKind"] as? String, "static")
        XCTAssertEqual(config["inferenceGatewayBaseUrl"] as? String, "http://127.0.0.1:45274")
        XCTAssertEqual(config["inferenceGatewayApiKey"] as? String, "baseten-switch-local")
        XCTAssertEqual(config["inferenceGatewayAuthScheme"] as? String, "bearer")
        XCTAssertEqual(config["chatTabEnabled"] as? Bool, true)
        XCTAssertEqual(config["autoModeEnabled"] as? Bool, false)
        XCTAssertNil(config["models"])
        for url in ["https://127.0.0.1:45274", "http://example.com:45274", "http://127.0.0.1", "http://127.0.0.1:0",
                    "http://127.0.0.1:65536", "http://user@127.0.0.1:45274", "http://127.0.0.1:45274/", "http://127.0.0.1:45274?x=1", "http://127.0.0.1:45274#x"] {
            XCTAssertThrowsError(try ClaudeDesktopConnectionSettings(baseURL: url, apiKey: "baseten-switch-local").configurationData(), url)
        }
        XCTAssertThrowsError(try ClaudeDesktopConnectionSettings(baseURL: connection.baseURL, apiKey: "synthetic-provider-credential").configurationData())
    }

    func testOptInProfileAndReconnectPolicyRoundTrip() throws {
        let reviewer = try XCTUnwrap(ClaudeDesktopAutoModeReviewer(model: "example/reviewer", modelID: "claude-baseten-model-123"))
        let enabled = ClaudeDesktopConnectionSettings(baseURL: connection.baseURL, apiKey: connection.apiKey, autoModeReviewer: reviewer)
        let settings = try XCTUnwrap(JSONSerialization.jsonObject(with: enabled.configurationData()) as? [String: Any])
        XCTAssertEqual(settings.count, 8)
        XCTAssertNil(settings["autoModeEnabled"])
        XCTAssertEqual(settings["autoModeClassifierModel"] as? String, reviewer.modelID)
        XCTAssertEqual(settings["inferenceGatewayAutoModeServerChecks"] as? Bool, false)
        XCTAssertEqual(settings["chatTabEnabled"] as? Bool, true)
        XCTAssertNil(settings["models"])
        for oldVersion in ["2.42304.0", "3.6556.1", "3.6556.2"] {
            XCTAssertThrowsError(try store().validate(appVersion: oldVersion, connection: enabled))
        }
        let currentVersion = "19.9903.1"
        try seed()
        try store().validate(appVersion: "18.35363.2", connection: enabled)
        try store().validate(appVersion: "18.57950.1", connection: enabled)
        for unverifiedVersion in ["18.57950.2", "19.9903.2"] {
            XCTAssertThrowsError(try store().validate(appVersion: unverifiedVersion, connection: enabled))
        }
        let originalDefault = try Data(contentsOf: library.appendingPathComponent("\(defaultID).json"))
        _ = try store().apply(appVersion: currentVersion, connection: connection, isClaudeRunning: { false })
        XCTAssertFalse(store().isConfigured(connection: enabled))
        _ = try store().apply(appVersion: currentVersion, connection: enabled, isClaudeRunning: { false })
        let id = try XCTUnwrap(read(library.appendingPathComponent("_meta.json"))["appliedId"] as? String)
        let profile = library.appendingPathComponent("\(id).json")
        let before = try Data(contentsOf: profile)
        XCTAssertEqual(before, try enabled.configurationData())
        XCTAssertTrue(store().isConfigured(connection: enabled))
        XCTAssertFalse(store().isConfigured(connection: connection))
        for override in [["autoModeClassifierModel": "claude-baseten-model-999"], ["inferenceGatewayAutoModeServerChecks": true], ["autoModeEnabled": true]] as [[String: Any]] {
            try write(settings.merging(override) { _, new in new }, to: profile)
            XCTAssertFalse(store().isConfigured(connection: enabled))
        }
        try before.write(to: profile)
        var calls = 0
        XCTAssertThrowsError(try store().apply(appVersion: currentVersion, connection: connection, isClaudeRunning: {
            calls += 1
            return calls == 5
        }))
        XCTAssertEqual(try Data(contentsOf: profile), before)
        XCTAssertTrue(store().isConfigured(connection: enabled))
        _ = try store().apply(appVersion: currentVersion, connection: connection, isClaudeRunning: { false })
        XCTAssertEqual(try Data(contentsOf: profile), try connection.configurationData())
        XCTAssertTrue(store().isConfigured(connection: connection))
        XCTAssertFalse(store().isConfigured(connection: enabled))
        _ = try store().apply(appVersion: currentVersion, connection: enabled, isClaudeRunning: { false })
        XCTAssertEqual(try Data(contentsOf: profile), before)
        XCTAssertEqual(try Data(contentsOf: library.appendingPathComponent("\(defaultID).json")), originalDefault)
    }

    func testSetupPreservesOriginalsAndRepeatedSetupUsesSameEntry() throws {
        try seed()
        let metaURL = library.appendingPathComponent("_meta.json")
        let rootURL = root.appendingPathComponent("claude_desktop_config.json")
        let originalMeta = try Data(contentsOf: metaURL)
        let originalRoot = try Data(contentsOf: rootURL)
        let originalDefault = try Data(contentsOf: library.appendingPathComponent("\(defaultID).json"))
        try store().validate(appVersion: version, connection: connection)
        XCTAssertFalse(fm.fileExists(atPath: state.path))
        let receipt = try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false })
        XCTAssertEqual(try Data(contentsOf: receipt.backupDirectoryURL.appendingPathComponent("1.data")), originalMeta)
        XCTAssertEqual(try Data(contentsOf: receipt.backupDirectoryURL.appendingPathComponent("2.data")), originalRoot)
        XCTAssertEqual(try fm.attributesOfItem(atPath: receipt.backupDirectoryURL.path)[.posixPermissions] as? Int, 0o700)
        XCTAssertEqual(try fm.attributesOfItem(atPath: receipt.backupDirectoryURL.appendingPathComponent("1.data").path)[.posixPermissions] as? Int, 0o600)
        XCTAssertEqual(try fm.attributesOfItem(atPath: metaURL.path)[.posixPermissions] as? Int, 0o640)
        let first = try read(metaURL)
        let appliedID = try XCTUnwrap(first["appliedId"] as? String)
        XCTAssertNotNil(appliedID.range(of: "^[a-f0-9-]{36}$", options: .regularExpression))
        let switchEntry = try XCTUnwrap((first["entries"] as? [[String: Any]])?.first(where: { $0["name"] as? String == "Baseten Switch" }))
        XCTAssertEqual(switchEntry["id"] as? String, appliedID)
        XCTAssertTrue(try fm.contentsOfDirectory(atPath: library.path).contains("\(appliedID).json"))
        XCTAssertEqual(first["extra"] as? String, "preserved")
        XCTAssertEqual((try read(rootURL)["preferences"] as? [String: String])?["theme"], "dark")
        XCTAssertEqual(try Data(contentsOf: library.appendingPathComponent("\(defaultID).json")), originalDefault)
        XCTAssertTrue(store().isConfigured(connection: connection))
        for appVersion in ["2.42304.0", "3.6556.2"] {
            _ = try store().apply(appVersion: appVersion, connection: connection, isClaudeRunning: { false })
            let second = try read(metaURL)
            XCTAssertEqual(first["appliedId"] as? String, second["appliedId"] as? String)
            XCTAssertEqual((second["entries"] as? [[String: Any]])?.count, 2)
            XCTAssertTrue(store().isConfigured(connection: connection))
        }
        let preview = ClaudeDesktopConnectionSettings(baseURL: "http://127.0.0.1:45374", apiKey: "baseten-switch-local")
        _ = try store(name: "Baseten Switch Preview").apply(appVersion: version, connection: preview, isClaudeRunning: { false })
        XCTAssertEqual((try read(metaURL)["entries"] as? [[String: Any]])?.count, 3)
        XCTAssertTrue(store(name: "Baseten Switch Preview").isConfigured(connection: preview))
        XCTAssertFalse(store().isConfigured(connection: connection))
    }

    func testFreshSetupAndManualEntryRecognition() throws {
        _ = try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false })
        XCTAssertTrue(store().isConfigured(connection: connection))
        try fm.removeItem(at: state.appendingPathComponent("ownership.json"))
        XCTAssertTrue(store().isConfigured(connection: connection))
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false }))
    }

    func testManualConnectionRecognitionIgnoresLocalKeyAndUnrelatedSettings() throws {
        let entry = library.appendingPathComponent("\(defaultID).json")
        let meta = library.appendingPathComponent("_meta.json")
        let config = root.appendingPathComponent("claude_desktop_config.json")
        try write(["appliedId": defaultID, "entries": [["id": defaultID, "name": "Local gateway"]]], to: meta)
        try write(["deploymentMode": "3p"], to: config)
        let settings: [String: Any] = [
            "inferenceProvider": "gateway",
            "inferenceGatewayBaseUrl": "http://127.0.0.1:45274",
            "inferenceCredentialKind": "static",
            "inferenceGatewayApiKey": "synthetic-local-key",
            "inferenceGatewayAuthScheme": "bearer",
        ]
        let reviewer = try XCTUnwrap(ClaudeDesktopAutoModeReviewer(model: "example/reviewer", modelID: "claude-baseten-model-123"))
        let enabled = ClaudeDesktopConnectionSettings(baseURL: connection.baseURL, apiKey: connection.apiKey, autoModeReviewer: reviewer)
        let exported = try enabled.configurationData()
        try exported.write(to: entry)
        XCTAssertTrue(store().isConfigured(connection: enabled))
        XCTAssertFalse(store().isConfigured(connection: connection))
        XCTAssertEqual(try Data(contentsOf: entry), exported)
        for preferences in [[:], ["autoModeClassifierModel": "custom"], ["chatTabEnabled": false, "autoModeEnabled": true, "extra": "preserved"]] as [[String: Any]] {
            try write(settings.merging(preferences) { _, new in new }, to: entry)
            let before = try [entry, meta, config].map { try Data(contentsOf: $0) }
            XCTAssertTrue(store().isConfigured(connection: connection))
            XCTAssertEqual(try [entry, meta, config].map { try Data(contentsOf: $0) }, before)
            XCTAssertFalse(fm.fileExists(atPath: state.path))
        }
    }

    func testManualConnectionRecognitionRejectsIncompatibleOrMalformedSettings() throws {
        let entry = library.appendingPathComponent("\(defaultID).json")
        try write(["appliedId": defaultID, "entries": [["id": defaultID, "name": "Local gateway"]]],
                  to: library.appendingPathComponent("_meta.json"))
        try write(["deploymentMode": "3p"], to: root.appendingPathComponent("claude_desktop_config.json"))
        let settings: [String: Any] = [
            "inferenceProvider": "gateway",
            "inferenceGatewayBaseUrl": "http://127.0.0.1:45274",
            "inferenceCredentialKind": "static",
            "inferenceGatewayApiKey": "synthetic-local-key",
            "inferenceGatewayAuthScheme": "bearer",
        ]
        let invalid: [(String, Any)] = [
            ("inferenceProvider", "firstParty"),
            ("inferenceGatewayBaseUrl", "http://127.0.0.1:45374"),
            ("inferenceGatewayBaseUrl", "http://example.invalid:45274"),
            ("inferenceCredentialKind", "helper-script"),
            ("inferenceGatewayAuthScheme", "unsupported"),
            ("inferenceGatewayApiKey", ""),
            ("inferenceGatewayApiKey", " \n\t"),
            ("inferenceGatewayApiKey", 1),
            ("inferenceGatewayApiKey", NSNull()),
        ]
        for (field, value) in invalid {
            var changed = settings
            changed[field] = value
            try write(changed, to: entry)
            XCTAssertFalse(store().isConfigured(connection: connection), field)
        }
        for field in settings.keys {
            var changed = settings
            changed.removeValue(forKey: field)
            try write(changed, to: entry)
            XCTAssertFalse(store().isConfigured(connection: connection), field)
        }
        try Data("{".utf8).write(to: entry)
        XCTAssertFalse(store().isConfigured(connection: connection))
    }

    func testUppercaseLibraryAndOwnershipIDsAreRefusedBeforeWrites() throws {
        let uppercaseID = "AAAAAAAA-BBBB-4CCC-8DDD-EEEEEEEEEEEE"
        let metaURL = library.appendingPathComponent("_meta.json")
        let entryURL = library.appendingPathComponent("\(uppercaseID).json")
        try write(["inferenceProvider": "firstParty"], to: entryURL)
        try write(["appliedId": uppercaseID, "entries": [["id": uppercaseID, "name": "Default"]]], to: metaURL)
        let beforeMeta = try Data(contentsOf: metaURL)
        let beforeEntry = try Data(contentsOf: entryURL)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false }))
        XCTAssertEqual(try Data(contentsOf: metaURL), beforeMeta)
        XCTAssertEqual(try Data(contentsOf: entryURL), beforeEntry)
        XCTAssertFalse(fm.fileExists(atPath: state.path))

        try fm.removeItem(at: entryURL)
        try seed()
        let ownershipURL = state.appendingPathComponent("ownership.json")
        try write(["Baseten Switch": uppercaseID], to: ownershipURL)
        let beforeOwnership = try Data(contentsOf: ownershipURL)
        let validMeta = try Data(contentsOf: metaURL)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false }))
        XCTAssertEqual(try Data(contentsOf: ownershipURL), beforeOwnership)
        XCTAssertEqual(try Data(contentsOf: metaURL), validMeta)
        XCTAssertEqual(try fm.contentsOfDirectory(atPath: state.path), ["ownership.json"])
    }

    func testUnsupportedManagedMalformedAndRunningStatesDoNotWrite() throws {
        try seed()
        let original = try Data(contentsOf: library.appendingPathComponent("_meta.json"))
        let rootURL = root.appendingPathComponent("claude_desktop_config.json")
        let defaultURL = library.appendingPathComponent("\(defaultID).json")
        let originalRoot = try Data(contentsOf: rootURL)
        let originalDefault = try Data(contentsOf: defaultURL)
        for appVersion in ["3.6556.3", "3.6557.0", "9.0.0"] {
            XCTAssertThrowsError(try store().validate(appVersion: appVersion, connection: connection))
            XCTAssertThrowsError(try store().apply(appVersion: appVersion, connection: connection, isClaudeRunning: { false }))
            XCTAssertEqual(try Data(contentsOf: library.appendingPathComponent("_meta.json")), original)
            XCTAssertEqual(try Data(contentsOf: rootURL), originalRoot)
            XCTAssertEqual(try Data(contentsOf: defaultURL), originalDefault)
            XCTAssertFalse(fm.fileExists(atPath: state.path))
        }
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: { true }))
        let policyURL = policy.appendingPathComponent("test-user/com.anthropic.claudefordesktop.plist")
        try write(["inferenceProvider": "gateway"], to: policyURL)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        try fm.removeItem(at: policyURL)
        for metadata: [String: Any] in [
            ["entries": "invalid"],
            ["entries": [["id": "../escape", "name": "Default"]]],
            ["entries": [["id": defaultID, "name": "A"], ["id": defaultID, "name": "B"]]],
            ["entries": [["id": defaultID, "name": "Baseten Switch"]]],
            ["entries": [["id": defaultID, "name": "Default"]], "hybridPointer": "external"],
        ] {
            try write(metadata, to: library.appendingPathComponent("_meta.json"))
            XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        }
        try Data("{".utf8).write(to: library.appendingPathComponent("_meta.json"))
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        try original.write(to: library.appendingPathComponent("_meta.json"))
        XCTAssertFalse(fm.fileExists(atPath: state.path))
    }

    func testSymlinkedFilesAndAncestorsAreRejected() throws {
        try seed()
        let meta = library.appendingPathComponent("_meta.json")
        let foreign = directory.appendingPathComponent("foreign.json")
        try fm.moveItem(at: meta, to: foreign)
        try fm.createSymbolicLink(at: meta, withDestinationURL: foreign)
        let bytes = try Data(contentsOf: foreign)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        XCTAssertEqual(try Data(contentsOf: foreign), bytes)
        try fm.removeItem(at: meta)
        try fm.moveItem(at: foreign, to: meta)
        let moved = directory.appendingPathComponent("other-support")
        try fm.moveItem(at: support, to: moved)
        try fm.createSymbolicLink(at: support, withDestinationURL: moved)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
    }

    func testUnreadableAndNonregularManagedPolicyFailClosed() throws {
        let policyURL = policy.appendingPathComponent("com.anthropic.claudefordesktop.plist")
        try write(["managed": true], to: policyURL, mode: 0)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        try fm.removeItem(at: policyURL)
        try fm.createDirectory(at: policyURL, withIntermediateDirectories: true)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        XCTAssertFalse(fm.fileExists(atPath: root.path))
    }

    func testFailedFreshSetupRemovesItsEmptyClaudeDirectories() throws {
        var calls = 0
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: {
            calls += 1
            return calls == 4
        }))
        XCTAssertFalse(fm.fileExists(atPath: root.path))
        XCTAssertFalse(fm.fileExists(atPath: state.appendingPathComponent("pending.json").path))
    }

    func testPartialFailureRollsBackExactBytesAndPermissions() throws {
        try seed()
        let original = try Data(contentsOf: library.appendingPathComponent("_meta.json"))
        var calls = 0
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: {
            calls += 1
            return calls == 5
        }))
        XCTAssertEqual(try Data(contentsOf: library.appendingPathComponent("_meta.json")), original)
        XCTAssertEqual(try fm.attributesOfItem(atPath: library.appendingPathComponent("_meta.json").path)[.posixPermissions] as? Int, 0o640)
        XCTAssertEqual(Set(try fm.contentsOfDirectory(atPath: library.path)), Set(["_meta.json", "\(defaultID).json"]))
        XCTAssertFalse(fm.fileExists(atPath: state.appendingPathComponent("pending.json").path))
    }

    func testInterruptedSetupCanBeValidatedAndRecoveredBeforeRetry() throws {
        try seed()
        var calls = 0
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: {
            calls += 1
            return calls >= 5
        }))
        XCTAssertTrue(fm.fileExists(atPath: state.appendingPathComponent("pending.json").path))
        XCTAssertFalse(store().isConfigured(connection: connection))
        let beforeValidation = try Data(contentsOf: library.appendingPathComponent("_meta.json"))
        try store().validate(appVersion: version, connection: connection)
        XCTAssertEqual(try Data(contentsOf: library.appendingPathComponent("_meta.json")), beforeValidation)
        _ = try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false })
        XCTAssertTrue(store().isConfigured(connection: connection))
        XCTAssertEqual((try read(library.appendingPathComponent("_meta.json"))["entries"] as? [[String: Any]])?.count, 2)
    }

    func testRecoveryRefusesToOverwriteSubsequentEdits() throws {
        try seed()
        var calls = 0
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: {
            calls += 1
            return calls >= 5
        }))
        let meta = library.appendingPathComponent("_meta.json")
        let edited = Data("{\"editedElsewhere\":true}".utf8)
        try edited.write(to: meta)
        XCTAssertThrowsError(try store().validate(appVersion: version, connection: connection))
        XCTAssertThrowsError(try store().apply(appVersion: version, connection: connection, isClaudeRunning: { false }))
        XCTAssertEqual(try Data(contentsOf: meta), edited)
        XCTAssertTrue(fm.fileExists(atPath: state.appendingPathComponent("pending.json").path))
    }
}
