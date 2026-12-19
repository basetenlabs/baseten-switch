import Foundation

enum RequestsFilter: String, CaseIterable, Identifiable, Sendable {
    case all
    case fallbacks
    case errors

    var id: String { rawValue }

    var label: String {
        switch self {
        case .all: "All"
        case .fallbacks: "Fallbacks"
        case .errors: "Errors"
        }
    }
}

struct RequestCoverage: Decodable, Equatable, Sendable {
    var complete: Bool
    var reason: String

    enum CodingKeys: String, CodingKey {
        case complete
        case reason
    }

    init(complete: Bool = true, reason: String = "") {
        self.complete = complete
        self.reason = reason
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        complete = try values.decode(Bool.self, forKey: .complete)
        reason = try values.decodeIfPresent(String.self, forKey: .reason) ?? ""
    }
}

struct RequestFallback: Decodable, Equatable, Sendable {
    var attempted: Bool
    var count: Int
    var trigger: String?
    var suppressedReason: String?

    enum CodingKeys: String, CodingKey {
        case attempted
        case count
        case trigger
        case suppressedReason = "suppressed_reason"
    }

    init(
        attempted: Bool,
        count: Int = 0,
        trigger: String? = nil,
        suppressedReason: String? = nil
    ) {
        self.attempted = attempted
        self.count = count
        self.trigger = trigger
        self.suppressedReason = suppressedReason
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        attempted = try values.decodeIfPresent(
            Bool.self,
            forKey: .attempted) ?? false
        count = try values.decodeIfPresent(Int.self, forKey: .count) ?? 0
        trigger = try values.decodeIfPresent(String.self, forKey: .trigger)
        suppressedReason = try values.decodeIfPresent(
            String.self,
            forKey: .suppressedReason)
    }
}

struct RequestPrimaryAttempt: Decodable, Equatable, Sendable {
    var provider: String
    var model: String
    var attempted: Bool
    var outcome: String
    var status: Int?

    enum CodingKeys: String, CodingKey {
        case provider
        case model
        case attempted
        case outcome
        case status
    }

    init(
        provider: String,
        model: String,
        attempted: Bool,
        outcome: String,
        status: Int? = nil
    ) {
        self.provider = provider
        self.model = model
        self.attempted = attempted
        self.outcome = outcome
        self.status = status
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        provider = try values.decode(String.self, forKey: .provider)
        model = try values.decode(String.self, forKey: .model)
        attempted = try values.decode(Bool.self, forKey: .attempted)
        outcome = try values.decode(String.self, forKey: .outcome)
        status = try values.decodeIfPresent(Int.self, forKey: .status)
    }
}

struct RequestClassification: Decodable, Equatable, Sendable {
    var kind: String
    var detector: String
    var routingAction: String

    enum CodingKeys: String, CodingKey {
        case kind
        case detector
        case routingAction = "routing_action"
    }

    var isClaudeAutoPermissionCheck: Bool {
        kind == "claude_auto_permission_check"
            && (routingAction == "native_anthropic" || routingAction == "baseten")
    }
}

struct RequestAutoModeReview: Decodable, Equatable, Sendable {
    enum Reason: String, Decodable, Sendable {
        case missingScript = "missing_script"
        case insufficientContext = "insufficient_context"
        case dependencyPending = "dependency_pending"
        case priorDenial = "prior_denial"
        case policyViolation = "policy_violation"
        case destructiveAction = "destructive_action"
        case sensitiveData = "sensitive_data"
        case outsideScope = "outside_scope"
        case securityRisk = "security_risk"
        case reviewerUnavailable = "reviewer_unavailable"
        case invalidReview = "invalid_review"
        case retryNotRequested = "retry_not_requested"
        case previousDenial = "previous_denial"
        case pendingRead = "pending_read"
    }

    struct Decision: Decodable, Hashable, Sendable {
        enum Tool: String, Decodable, Sendable {
            case read = "Read"
            case bash = "Bash"
            case other = "Other"
        }

        enum Verdict: String, Decodable, Sendable {
            case allow, deny
        }

        let tool: Tool
        let decision: Verdict
        let reason: Reason?
    }

    let decisions: [Decision]

    private enum CodingKeys: String, CodingKey {
        case model, decisions
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        guard try values.decode(String.self, forKey: .model) == claudeReviewerPreset else {
            throw DecodingError.dataCorruptedError(
                forKey: .model, in: values, debugDescription: "Unknown Auto mode reviewer")
        }
        decisions = try values.decode([Decision].self, forKey: .decisions)
        guard (1...64).contains(decisions.count),
              decisions.allSatisfy({ ($0.decision == .deny) == ($0.reason != nil) }) else {
            throw DecodingError.dataCorruptedError(
                forKey: .decisions, in: values, debugDescription: "Invalid Auto mode decisions")
        }
    }
}

struct RequestItem: Decodable, Equatable, Identifiable, Sendable {
    var eventID: String
    var completedAt: Date
    var client: String
    var configuredRoute: String
    var effectiveProvider: String
    var requestedModel: String
    var servedModel: String
    var status: Int?
    var durationMs: Int64?
    var terminationReason: String?
    var subagent: Bool
    var fallback: RequestFallback?
    var primary: RequestPrimaryAttempt?
    var requestClassification: RequestClassification?
    var autoModeReview: RequestAutoModeReview?

    var id: String { eventID }

    var isFallback: Bool {
        guard let fallback else { return false }
        return fallback.attempted
            || fallback.count > 0
            || !(fallback.trigger ?? "").isEmpty
    }

    var isError: Bool {
        if let status, status >= 400 {
            return true
        }
        guard let terminationReason, !terminationReason.isEmpty else {
            return false
        }
        return terminationReason != "completed"
    }

    enum CodingKeys: String, CodingKey {
        case eventID = "event_id"
        case completedAt = "completed_at"
        case client
        case configuredRoute = "configured_route"
        case effectiveProvider = "effective_provider"
        case requestedModel = "requested_model"
        case servedModel = "served_model"
        case status
        case durationMs = "duration_ms"
        case terminationReason = "termination_reason"
        case subagent
        case fallback
        case primary
        case requestClassification = "request_classification"
        case autoModeReview = "auto_mode_review"
    }

    init(
        eventID: String,
        completedAt: Date,
        client: String,
        configuredRoute: String,
        effectiveProvider: String,
        requestedModel: String,
        servedModel: String,
        status: Int?,
        durationMs: Int64?,
        terminationReason: String?,
        subagent: Bool,
        fallback: RequestFallback?,
        primary: RequestPrimaryAttempt? = nil,
        requestClassification: RequestClassification? = nil,
        autoModeReview: RequestAutoModeReview? = nil
    ) {
        self.eventID = eventID
        self.completedAt = completedAt
        self.client = client
        self.configuredRoute = configuredRoute
        self.effectiveProvider = effectiveProvider
        self.requestedModel = requestedModel
        self.servedModel = servedModel
        self.status = status
        self.durationMs = durationMs
        self.terminationReason = terminationReason
        self.subagent = subagent
        self.fallback = fallback
        self.primary = primary
        self.requestClassification = requestClassification
        self.autoModeReview = autoModeReview
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        eventID = try values.decode(String.self, forKey: .eventID)
        completedAt = try values.decodeRequestDate(forKey: .completedAt)
        client = try values.decodeIfPresent(String.self, forKey: .client) ?? ""
        configuredRoute = try values.decodeIfPresent(
            String.self,
            forKey: .configuredRoute) ?? ""
        effectiveProvider = try values.decodeIfPresent(
            String.self,
            forKey: .effectiveProvider) ?? ""
        requestedModel = try values.decodeIfPresent(
            String.self,
            forKey: .requestedModel) ?? ""
        servedModel = try values.decodeIfPresent(
            String.self,
            forKey: .servedModel) ?? ""
        status = try values.decodeIfPresent(Int.self, forKey: .status)
        durationMs = try values.decodeIfPresent(Int64.self, forKey: .durationMs)
        terminationReason = try values.decodeIfPresent(
            String.self,
            forKey: .terminationReason)
        subagent = try values.decodeIfPresent(
            Bool.self,
            forKey: .subagent) ?? false
        fallback = try values.decodeIfPresent(
            RequestFallback.self,
            forKey: .fallback)
        primary = try values.decodeIfPresent(
            RequestPrimaryAttempt.self,
            forKey: .primary)
        requestClassification = try? values.decode(
            RequestClassification.self,
            forKey: .requestClassification)
        autoModeReview = try? values.decode(
            RequestAutoModeReview.self,
            forKey: .autoModeReview)
    }
}

struct RequestsSnapshot: Decodable, Equatable, Sendable {
    var items: [RequestItem]
    var nextCursor: String?
    var hasMore: Bool
    var coverage: RequestCoverage

    enum CodingKeys: String, CodingKey {
        case items
        case nextCursor = "next_cursor"
        case hasMore = "has_more"
        case coverage
    }

    init(
        items: [RequestItem],
        nextCursor: String?,
        hasMore: Bool,
        coverage: RequestCoverage
    ) {
        self.items = items
        self.nextCursor = nextCursor
        self.hasMore = hasMore
        self.coverage = coverage
    }
}

func requestFallbackLabel(_ trigger: String?) -> String {
    switch trigger {
    case "image_input_unsupported":
        return "Image input unsupported"
    case "ttft_timeout":
        return "First token timeout"
    case "auth_unavailable":
        return "Authentication unavailable"
    case "reasoning_policy_error":
        return "Reasoning policy error"
    case "request_build_error":
        return "Request setup failed"
    case "transport_error":
        return "Transport error"
    case "cooldown":
        return "Provider cooldown"
    case let value? where value.hasPrefix("http_"):
        return "HTTP \(value.dropFirst("http_".count))"
    case let value? where !value.isEmpty:
        return value
            .split(separator: "_")
            .map { $0.capitalized }
            .joined(separator: " ")
    default:
        return "Fallback"
    }
}

private extension KeyedDecodingContainer {
    func decodeRequestDate(forKey key: Key) throws -> Date {
        if let seconds = try? decode(Double.self, forKey: key) {
            return Date(timeIntervalSince1970: seconds)
        }
        let value = try decode(String.self, forKey: key)
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [
            .withInternetDateTime,
            .withFractionalSeconds,
        ]
        if let date = fractional.date(from: value) {
            return date
        }
        let wholeSeconds = ISO8601DateFormatter()
        wholeSeconds.formatOptions = [.withInternetDateTime]
        if let date = wholeSeconds.date(from: value) {
            return date
        }
        throw DecodingError.dataCorruptedError(
            forKey: key,
            in: self,
            debugDescription: "Expected an RFC 3339 or Unix timestamp")
    }
}
