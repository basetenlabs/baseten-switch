import Foundation

enum ConnectionClient: String, CaseIterable {
    case claudeCode = "claude-code"
    case codex

    var command: String { self == .claudeCode ? "claude" : "codex" }
}

struct ClientConnectionStatus: Decodable, Equatable {
    enum State: String, Decodable {
        case connected, disconnected, conflict, unavailable
    }

    let state: State
    let enabled: Bool
    let revision: String?
    let error: String?
    let pickerIssue: String?

    private enum CodingKeys: String, CodingKey {
        case state, enabled, revision, error
        case pickerIssue = "picker_issue"
    }

    static let unavailable = Self(state: .unavailable, enabled: false, revision: nil, error: nil)

    init(state: State, enabled: Bool, revision: String?, error: String? = nil) {
        self.state = state
        self.enabled = enabled
        self.revision = revision
        self.error = error
        self.pickerIssue = nil
    }

    static func read(_ result: CLIExecutionResult) -> Self {
        guard !result.timedOut,
              let status = try? JSONDecoder().decode(Self.self, from: Data(result.standardOutput.utf8))
        else { return .unavailable }
        return status
    }

    func failureMessage(_ client: ConnectionClient) -> String {
        switch error {
        case "stale": return "Settings changed. Review the current connection and try again."
        case "conflict": return "Existing settings need your attention. Review them before continuing."
        case "disabled": return "This client is disabled in the Switch gateway configuration."
        case "unavailable": return "Switch couldn’t read the client settings. Check file permissions and try again."
        default: return "Switch couldn’t confirm the change to \(clientDisplayName(client.rawValue)). Check the connection and try again."
        }
    }
}

struct ConnectionChange: Identifiable {
    enum Action: String { case connect, replace, disconnect }

    let client: ConnectionClient
    let action: Action
    let status: ClientConnectionStatus
    let token: RoutingToken
    let id = UUID()

    init?(client: ConnectionClient, status: ClientConnectionStatus, token: RoutingToken, remove: Bool) {
        guard status.revision?.isEmpty == false else { return nil }
        switch (status.state, remove) {
        case (.connected, true):
            action = .disconnect
        case (.conflict, false) where client == .claudeCode && status.enabled:
            action = .replace
        case (.disconnected, false) where client == .codex || status.enabled:
            action = .connect
        case (.connected, false) where client == .codex && !status.enabled:
            action = .connect
        default:
            return nil
        }
        self.client = client
        self.status = status
        self.token = token
    }

    var enablesListener: Bool { client == .codex && action == .connect && !status.enabled }

    var arguments: [String] {
        [client.command, "connection", action.rawValue, "--revision", status.revision ?? ""]
            + (enablesListener ? ["--enable-client"] : [])
    }

    func confirmed(by current: ClientConnectionStatus) -> Bool {
        switch action {
        case .connect, .replace:
            return current.state == .connected && current.enabled
        case .disconnect:
            return current.state == .disconnected || current.state == .conflict
        }
    }
}
