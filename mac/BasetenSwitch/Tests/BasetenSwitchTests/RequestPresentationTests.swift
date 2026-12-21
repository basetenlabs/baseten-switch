import Foundation
import XCTest
@testable import BasetenSwitch

final class RequestPresentationTests: XCTestCase {
    @MainActor
    func testRequestsDestinationAndToolbarRefreshRouting() {
        let navigation = RouterWindowNavigation()
        navigation.prepareForShow(destination: .requests)

        XCTAssertEqual(navigation.selection, .requests)
        XCTAssertTrue(
            toolbarRefreshesRequests(selection: navigation.selection))
        XCTAssertFalse(toolbarRefreshesRequests(selection: .traffic))
        XCTAssertFalse(toolbarRefreshesTraffic(selection: .requests))
        XCTAssertFalse(toolbarRefreshesModelCatalog(selection: .requests))
    }

    func testImageFallbackUsesHumanReason() {
        let fallback = RequestFallback(
            attempted: true,
            count: 1,
            trigger: "image_input_unsupported")

        XCTAssertEqual(
            requestFallbackReason(fallback),
            "Image input unsupported")
    }

    func testSuppressedFallbackUsesSettingAndTargetCopy() {
        let disabled429 = RequestFallback(
            attempted: false,
            suppressedReason: "policy_disabled_http_429")
        XCTAssertEqual(
            requestFallbackReason(disabled429),
            "Disabled by setting")
        XCTAssertEqual(
            requestFallbackHelp(disabled429),
            "Automatic fallback for HTTP 429 is disabled by setting.")

        let disabled5xx = RequestFallback(
            attempted: false,
            suppressedReason: "policy_disabled_http_5xx")
        XCTAssertEqual(
            requestFallbackReason(disabled5xx),
            "Disabled by setting")
        XCTAssertEqual(
            requestFallbackHelp(disabled5xx),
            "Automatic fallback for HTTP 5xx is disabled by setting.")

        let missingTarget = RequestFallback(
            attempted: false,
            suppressedReason: "native_target_unconfigured")
        XCTAssertEqual(
            requestFallbackReason(missingTarget),
            "Fallback target not configured")
        XCTAssertFalse(RequestItem(
            eventID: "suppressed",
            completedAt: Date(),
            client: "claude-code",
            configuredRoute: "baseten",
            effectiveProvider: "baseten",
            requestedModel: "claude-baseten-glm",
            servedModel: "zai-org/GLM",
            status: 429,
            durationMs: 1,
            terminationReason: "completed",
            subagent: false,
            fallback: disabled429).isFallback)
    }

    func testRouteAndModelLabelsShowRequestedToServedPath() throws {
        let item = requestItem()
        let primary = try XCTUnwrap(item.primary)

        XCTAssertEqual(
            requestModelLabel(item),
            "claude-opus-4-8 → claude-opus-4-8-20260701")
        XCTAssertEqual(
            requestRouteLabel(item),
            "Baseten → Anthropic")
        XCTAssertEqual(
            requestServedProviderLabel(item),
            "claude-opus-4-8-20260701 · Anthropic")
        XCTAssertEqual(
            requestPrimaryProviderLabel(primary),
            "zai-org/GLM-5.2 · Baseten")
        XCTAssertEqual(
            requestPrimaryRoutingLabel(primary),
            "zai-org/GLM-5.2 · Baseten")
        XCTAssertEqual(
            requestPrimaryStateLabel(primary),
            "HTTP 503")
        XCTAssertEqual(
            requestRoutingAccessibilityLabel(item),
            "Primary zai-org/GLM-5.2 · Baseten, HTTP 503. "
                + "Served by claude-opus-4-8-20260701 · Anthropic")
        XCTAssertEqual(requestResultLabel(item), "HTTP 200")
    }

    func testBypassedPrimaryIsExplicitlyNotAttempted() throws {
        var item = requestItem()
        item.primary = RequestPrimaryAttempt(
            provider: "baseten",
            model: "zai-org/GLM-5.2",
            attempted: false,
            outcome: "cooldown")
        let primary = try XCTUnwrap(item.primary)

        XCTAssertEqual(
            requestPrimaryStateLabel(primary),
            "Not attempted")
        XCTAssertEqual(
            requestPrimaryRoutingLabel(primary),
            "zai-org/GLM-5.2 · Baseten · Not attempted")
        XCTAssertTrue(
            requestRoutingAccessibilityLabel(item)
                .contains("Not attempted"))
    }

    func testCoverageAndFilterSpecificEmptyStates() {
        XCTAssertNil(
            requestCoverageMessage(
                RequestCoverage(complete: true)))
        XCTAssertEqual(
            requestCoverageMessage(
                RequestCoverage(
                    complete: false,
                    reason: "retention boundary")),
            "Partial request history: retention boundary")
        XCTAssertEqual(
            requestsEmptyTitle(filter: .fallbacks),
            "No fallback requests")
        XCTAssertEqual(
            requestsEmptyDetail(filter: .errors),
            "Requests that end in an error will appear here.")
    }

    func testAutoCheckTypeUsesServerKindAndRoutingAction() {
        var item = requestItem()
        XCTAssertNil(requestTypeLabel(item))
        XCTAssertNil(requestTypeDescription(item))

        item.requestClassification = RequestClassification(
            kind: "claude_auto_permission_check",
            detector: "claude_auto_v1",
            routingAction: "native_anthropic")

        XCTAssertEqual(requestTypeLabel(item), "Auto check")
        XCTAssertEqual(
            requestTypeDescription(item),
            "Switch identified this as a Claude Code Auto permission check "
                + "and routed it to Anthropic.")

        item.requestClassification?.detector = "future_detector"
        XCTAssertEqual(requestTypeLabel(item), "Auto check")
        XCTAssertNotNil(requestTypeDescription(item))

        item.requestClassification?.routingAction = "future_action"
        XCTAssertNil(requestTypeLabel(item))
        XCTAssertNil(requestTypeDescription(item))
    }

    func testAutoCheckTypeExplainsAnthropicAuthFailures() {
        var item = requestItem()
        item.requestClassification = RequestClassification(
            kind: "claude_auto_permission_check",
            detector: "claude_auto_v1",
            routingAction: "native_anthropic")
        let unauthorized = "Switch identified this as a Claude Code Auto "
            + "permission check and routed it to Anthropic. Anthropic "
            + "rejected the request credentials. Auto checks require a "
            + "Claude login or Anthropic API key accepted by Anthropic."
        let forbidden = "Switch identified this as a Claude Code Auto "
            + "permission check and routed it to Anthropic. Anthropic denied "
            + "access to the request. Check the Claude login or Anthropic API "
            + "key, plus the account and model permissions."

        item.status = 401
        XCTAssertEqual(requestTypeDescription(item), unauthorized)

        item.status = 403
        XCTAssertEqual(requestTypeDescription(item), forbidden)

        item.status = 429
        XCTAssertEqual(
            requestTypeDescription(item),
            "Switch identified this as a Claude Code Auto permission check "
                + "and routed it to Anthropic.")
    }

    func testReviewerStatusSeparatesFailuresFromDenialsAndUnrelatedFlashRequests() throws {
        var item = requestItem()
        item.servedModel = claudeReviewerPreset
        item.status = 503
        XCTAssertNil(item.claudeReviewOutcome)
        item.requestClassification = RequestClassification(
            kind: "claude_auto_permission_check", detector: "claude_auto_v1", routingAction: "baseten")
        XCTAssertEqual(item.claudeReviewOutcome, .failed)
        item.status = 200
        XCTAssertEqual(item.claudeReviewOutcome, .reviewed)

        for reason in ["reviewer_unavailable", "invalid_review"] {
            let failed = try reviewedRequest([
                ["tool": "Bash", "decision": "deny", "reason": reason],
            ])
            XCTAssertFalse(failed.isError)
            XCTAssertEqual(failed.claudeReviewOutcome, .failed)
        }
        let denied = try reviewedRequest([
            ["tool": "Bash", "decision": "deny", "reason": "policy_violation"],
        ])
        XCTAssertEqual(denied.claudeReviewOutcome, .reviewed)
    }

    func testBundledReviewKeepsPermissionAndHTTPResultsSeparate() throws {
        let item = try reviewedRequest([
            ["tool": "Read", "decision": "allow"],
            ["tool": "Bash", "decision": "deny", "reason": "missing_script"],
        ])
        let line = RequestReviewPresentation(try XCTUnwrap(item.autoModeReview))
        XCTAssertEqual(line.summary, "Auto mode · GLM-5.3-Flash · Read allowed")
        XCTAssertEqual(line.denials, ["Bash denied · The script contents were unavailable."])
        XCTAssertNil(requestTypeLabel(item))
        XCTAssertEqual(requestResultLabel(item), "HTTP 200")
        XCTAssertFalse(requestIsError(item))
        XCTAssertFalse(requestIsFallback(item))
    }

    func testBundledReviewLabelsFailuresAndCombinesDuplicates() throws {
        let allowed = ["tool": "Read", "decision": "allow"]
        let blocked = ["tool": "Bash", "decision": "deny", "reason": "reviewer_unavailable"]
        let item = try reviewedRequest([blocked, blocked])
        let line = RequestReviewPresentation(try XCTUnwrap(item.autoModeReview))
        XCTAssertEqual(line.denials, ["Switch flagged Bash ×2 · The reviewer was unavailable."])
        let valid = try reviewedRequest([allowed])
        let success = RequestReviewPresentation(try XCTUnwrap(valid.autoModeReview))
        XCTAssertTrue(success.denials.isEmpty)
        XCTAssertEqual(success.summary, "Auto mode · GLM-5.3-Flash · Read allowed")
    }

    func testBundledReviewDistinguishesSwitchChecksFromReviewerDenials() throws {
        let item = try reviewedRequest([
            ["tool": "Bash", "decision": "deny", "reason": "retry_not_requested"],
            ["tool": "Bash", "decision": "deny", "reason": "previous_denial"],
            ["tool": "Bash", "decision": "deny", "reason": "pending_read"],
            ["tool": "Bash", "decision": "deny", "reason": "prior_denial"],
        ])
        let line = RequestReviewPresentation(try XCTUnwrap(item.autoModeReview))
        XCTAssertEqual(line.denials, [
            "Switch flagged Bash · A new user request is required after a failed review.",
            "Switch flagged Bash · An earlier safety denial still applies.",
            "Switch flagged Bash · Read the script first, then request a new review before running it.",
            "Bash denied · The action repeated a blocked request.",
        ])
    }

    func testBundledReviewExplainsEachDenialWithoutDisplayingRawCodes() throws {
        let codes = [
            "insufficient_context", "dependency_pending", "prior_denial", "policy_violation",
            "destructive_action", "sensitive_data", "outside_scope", "security_risk", "invalid_review",
        ]
        let item = try reviewedRequest(codes.map { ["tool": "Other", "decision": "deny", "reason": $0] })
        let line = RequestReviewPresentation(try XCTUnwrap(item.autoModeReview))
        XCTAssertEqual(line.denials.count, codes.count)
        XCTAssertEqual(line.denials.first, "Other tool denied · There was too little context to assess the action.")
        XCTAssertEqual(line.denials.last, "Switch flagged Other tool · The reviewer returned an invalid result.")
        for (denial, code) in zip(line.denials, codes) {
            XCTAssertFalse(denial.contains(code))
        }
    }

    func testMalformedReviewIsDroppedWithoutLosingTheRequest() throws {
        let valid = ["tool": "Bash", "decision": "allow"]
        XCTAssertNil(requestItem().autoModeReview)
        XCTAssertNil(try reviewedRequest([valid], model: "example/unknown").autoModeReview)
        for decisions in [
            [], Array(repeating: valid, count: 65),
            [valid, ["tool": "untrusted", "decision": "allow"]],
            [["tool": "Bash", "decision": "unknown"]],
            [["tool": "Bash", "decision": "deny"]],
            [["tool": "Bash", "decision": "deny", "reason": "untrusted"]],
            [["tool": "Bash", "decision": "allow", "reason": "missing_script"]],
        ] {
            let item = try reviewedRequest(decisions)
            XCTAssertNil(item.autoModeReview)
            XCTAssertEqual(item.status, 200)
        }
    }

    private func reviewedRequest(
        _ decisions: [[String: String]], model: String = "zai-org/GLM-5.3-Flash"
    ) throws -> RequestItem {
        let review: [String: Any] = ["model": model, "decisions": decisions]
        let json = try JSONSerialization.data(withJSONObject: [
            "event_id": "synthetic-review", "completed_at": 1_800_000_000, "status": 200,
            "client": "claude-code", "effective_provider": "baseten", "auto_mode_review": review,
        ])
        return try JSONDecoder().decode(RequestItem.self, from: json)
    }

    private func requestItem() -> RequestItem {
        RequestItem(
            eventID: "0123456789abcdef0123456789abcdef",
            completedAt: Date(timeIntervalSince1970: 1_800_000_000),
            client: "claude-code",
            configuredRoute: "baseten",
            effectiveProvider: "anthropic",
            requestedModel: "claude-opus-4-8",
            servedModel: "claude-opus-4-8-20260701",
            status: 200,
            durationMs: 1_234,
            terminationReason: "completed",
            subagent: false,
            fallback: RequestFallback(
                attempted: true,
                count: 1,
                trigger: "http_503"),
            primary: RequestPrimaryAttempt(
                provider: "baseten",
                model: "zai-org/GLM-5.2",
                attempted: true,
                outcome: "http_error",
                status: 503))
    }
}
