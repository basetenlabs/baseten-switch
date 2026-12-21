import Foundation
import XCTest
@testable import BasetenSwitch

final class ClaudeDesktopConnectionTests: XCTestCase {
    private let version = ClaudeDesktopConnectionSettings.serverReviewVersion
    private let now = Date(timeIntervalSince1970: 1_750_000_000)

    private func status(
        served: String? = nil, reviewer: Bool = false, model: String = "example/chat",
        ready: Bool = true, auth: String = "ready"
    ) throws -> ClaudeDesktopStatus {
        var connection: [String: Any] = [
            "provider": "gateway", "base_url": "http://127.0.0.1:45274",
            "api_key": ClaudeDesktopStatus.placeholderKey, "auth_scheme": "bearer",
            "model_discovery": true, "auto_mode": reviewer,
        ]
        if reviewer {
            connection["auto_mode_classifier"] = [
                "model": model, "model_id": "claude-baseten-model-1", "server_review": true,
            ]
        }
        var payload: [String: Any] = [
            "client": "claude-desktop", "configured": true, "enabled": true,
            "connection": connection, "model_list_revision": "current",
            "model_picker": ["enabled": true, "models": [[
                "slug": model, "alias": "chat", "label": "Chat", "description": "Example",
            ]]],
            "runtime": ["state": "ready", "currently_bound": ready, "desired_matches_active": ready],
            "auth": ["state": auth],
            "request_evidence": ["state": "not_observed", "scope": "recent_500_requests"],
        ]
        if let served {
            payload["model_discovery"] = [
                "revision": served, "model_count": 1,
                "last_served_at": ISO8601DateFormatter().string(from: now),
            ]
        }
        let data = try JSONSerialization.data(withJSONObject: payload)
        return try XCTUnwrap(ClaudeDesktopStatus(json: String(decoding: data, as: UTF8.self)))
    }

    func testVerificationRequiresCurrentDiscoveryAfterTheMostRecentLaunch() throws {
        let current = try status(served: "current")
        let launched = now.addingTimeInterval(-1)
        func projected(_ status: ClaudeDesktopStatus, launch: Date?) -> ClaudeDesktopConnectionState {
            .resolve(status, profile: .applied, appVersion: version, runningSince: launch,
                     needsRestart: false, now: now.addingTimeInterval(2))
        }
        XCTAssertEqual(projected(try status(), launch: launched), .waiting)
        XCTAssertEqual(projected(try status(served: "old"), launch: launched), .waiting)
        XCTAssertEqual(projected(current, launch: nil), .waiting)
        XCTAssertEqual(projected(current, launch: now.addingTimeInterval(1)), .waiting)
        XCTAssertEqual(projected(current, launch: launched), .verified)
        XCTAssertEqual(projected(try status(served: "current", ready: false), launch: launched), .unavailable)
        XCTAssertEqual(projected(try status(served: "current", auth: "signed_out"), launch: launched), .unavailable)
        XCTAssertFalse(current.hasCurrentDiscovery(since: .distantPast, now: now.addingTimeInterval(-6)))
    }

    func testSettingsAndPendingChangesTakePrecedenceOverEarlierRequests() throws {
        let loaded = try status(served: "current", model: claudeReviewerPreset)
        let review = try status(served: "current", reviewer: true, model: claudeReviewerPreset)
        let support = URL(fileURLWithPath: "/private/tmp/\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: support, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: support) }
        let store = ClaudeDesktopConfigurationStore(
            applicationSupportURL: support,
            managedPreferencesURL: support.appendingPathComponent("Managed Preferences"))
        func projected(_ status: ClaudeDesktopStatus, pending: Bool = false, appVersion: String? = nil)
            -> ClaudeDesktopConnectionState
        {
            let profile = store.profileState(connection: status.connectionSettings, appVersion: appVersion ?? version)
            return .resolve(status, profile: profile, appVersion: appVersion ?? version,
                            runningSince: now, needsRestart: pending, now: now)
        }
        XCTAssertEqual(projected(loaded), .disconnected)
        XCTAssertEqual(projected(loaded, appVersion: "0.0.0"), .manual)
        XCTAssertTrue(try FileManager.default.contentsOfDirectory(atPath: support.path).isEmpty)
        _ = try store.apply(appVersion: version, connection: loaded.connectionSettings, isClaudeRunning: { false })
        XCTAssertEqual(projected(loaded, pending: true), .pending)
        XCTAssertEqual(projected(review), .pending)
        XCTAssertTrue(store.isConfigured(connection: loaded.connectionSettings))
    }

    func testRestartConfirmationMustStillMatchTheSelectedModelsAndReviewer() throws {
        let initial = try status(model: claudeReviewerPreset)
        let request = ClaudeDesktopSetupRequest(
            installation: .init(url: URL(fileURLWithPath: "/Applications/Example.app"), version: version),
            connection: initial.connectionSettings, models: initial.modelPicker.models)
        XCTAssertTrue(request.matches(initial))
        XCTAssertFalse(request.matches(try status()))
        XCTAssertFalse(request.matches(try status(reviewer: true, model: claudeReviewerPreset)))
        XCTAssertFalse(request.matches(try status(model: claudeReviewerPreset, auth: "signed_out")))
        XCTAssertFalse(request.matches(nil))
    }
}
