import SwiftUI

struct ClientConnections: View {
    enum Page: Equatable { case overview, claude, client(ConnectionClient) }

    @ObservedObject var state: BasetenSwitchState
    let page: Page
    let isPreview: Bool
    let navigation: RouterWindowNavigation
    @State private var change: ConnectionChange?
    @State private var showConflict = false
    @State private var launchProfile: ClientConnectionStatus?

    private var clients: [String] {
        switch page {
        case .overview: return ["claude-code", "claude-desktop", "codex"]
        case .claude: return ["claude-code", "claude-desktop"]
        case .client(let client): return [client.rawValue]
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            VStack(spacing: 0) {
                ForEach(clients, id: \.self) { name in
                    if name != clients.first { Divider() }
                    if let client = ConnectionClient(rawValue: name) {
                        clientRow(client)
                    } else {
                        desktopRow
                    }
                }
                if page == .client(.codex), hasProfile && canLaunch {
                    Divider()
                    HStack(spacing: 10) {
                        Image(systemName: "terminal").foregroundStyle(.secondary)
                        Text(CodexSession.command).font(.system(.callout, design: .monospaced))
                            .textSelection(.enabled)
                        Spacer()
                        Button("Copy") {
                            NSPasteboard.general.clearContents()
                            NSPasteboard.general.setString(CodexSession.command, forType: .string)
                        }
                        .accessibilityLabel("Copy Codex command")
                    }
                    .padding(14)
                }
            }
            .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 9))
            .overlay {
                RoundedRectangle(cornerRadius: 9)
                    .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                    .allowsHitTesting(false)
            }
            if page == .client(.codex), hasProfile {
                Button("Remove profile…") { confirm(.codex, remove: true) }
                    .buttonStyle(.link)
                    .disabled(!canChange)
            }
        }
        .task(id: state.gatewayUp ? state.routingSnapshot?.token : nil) {
            guard !isPreview else { return }
            if page == .overview { state.requestClaudeDesktopStatusRefresh() }
            for name in clients {
                if let client = ConnectionClient(rawValue: name) {
                    await state.refreshConnection(client)
                }
            }
        }
        .sheet(item: $change) { request in
            ConnectionConfirmation(state: state, change: request)
                .task { if request.client == .claudeCode { await state.refreshClaudeCodeReviewerStatus() } }
        }
        .alert("Existing profile found", isPresented: $showConflict) {
            Button("Cancel", role: .cancel) {}
            Button("Check again") { Task { await state.refreshConnection(.codex) } }
        } message: {
            Text("A profile named baseten already exists. Switch won’t overwrite it. Move or rename the profile, then check again.")
        }
        .sheet(isPresented: Binding(
            get: { launchProfile != nil },
            set: { if !$0 { launchProfile = nil } }
        )) {
            CodexSessionSheet {
                await state.refreshConnection(.codex)
                return canChange && canLaunch && state.connections[.codex] == launchProfile
            }
        }
    }

    private var canChange: Bool { !isPreview && state.canMutateRouting && !state.hasAnyConfigMutation }
    private var hasProfile: Bool { state.connections[.codex]?.state == .connected }
    private var canLaunch: Bool {
        state.variant.channel == .stable && state.confirmedGlobalRoutingEnabled
            && state.connections[.codex]?.enabled == true
            && state.clients.contains { $0.name == "codex" && $0.currentlyBound }
    }

    private func confirm(_ client: ConnectionClient, remove: Bool) {
        guard canChange, let status = state.connections[client], let token = state.routingSnapshot?.token else { return }
        change = ConnectionChange(client: client, status: status, token: token, remove: remove)
    }

    private var desktopRow: some View {
        let desktop = claudeDesktopConnectionState(state)
        let empty = desktop == .disconnected && state.claudeDesktopStatus?.modelPicker.models.isEmpty == true
        let tone: Tone = switch desktop {
        case .verified: .ready
        case .pending, .manual, .waiting, .unavailable: .attention
        case .checking, .disconnected: .normal
        }
        let detail = empty ? "Choose at least one model to connect." : desktop.detail
        return row("claude-desktop", title: desktop.title, detail: detail, tone: tone) {
            if desktop == .checking {
                ProgressView().controlSize(.small)
            } else {
                Button(empty ? "Choose models…" : desktop.actionTitle) {
                    switch desktop {
                    case .pending, .disconnected, .manual: navigation.openDesktopSetup()
                    case .waiting: state.requestClaudeDesktopStatusRefresh()
                    default: navigation.selection = .client("claude-desktop")
                    }
                }
                .disabled(isPreview || state.hasAnyConfigMutation)
                .accessibilityIdentifier("claude-desktop-connection")
            }
        }
    }

    @ViewBuilder
    private func clientRow(_ client: ConnectionClient) -> some View {
        let name = client.rawValue
        let code = client == .claudeCode
        let status = state.connections[client]
        let paused = !state.confirmedGlobalRoutingEnabled
        if !state.gatewayUp || status?.state == .unavailable {
            row(name, title: "Unavailable", detail: state.gatewayUp
                ? "Switch couldn’t read the settings. Check file permissions and try again."
                : "Waiting for the local gateway.", tone: .attention) {
                Button("Check again") { Task { await state.refreshConnection(client) } }
                    .disabled(isPreview || !state.gatewayUp)
            }
        } else if state.changingConnection == client || status == nil {
            row(name, title: state.changingConnection == client ? "Saving…" : "Checking…", detail: "") {
                ProgressView().controlSize(.small)
            }
        } else if let status {
            let connected = status.state == .connected
            let conflict = status.state == .conflict
            let disabled = code && !status.enabled
            let summary = summary(client, status: status)
            row(name, title: summary.title, detail: summary.detail, tone: summary.tone) {
                if connected && code && page == .overview {
                    Button("Manage") { navigation.selection = .client(name) }
                } else if connected && code {
                    Button("Disconnect…") { confirm(client, remove: true) }
                        .disabled(!canChange)
                } else if conflict && !code {
                    Button("Review…") { showConflict = true }.disabled(isPreview)
                } else if connected && !code && status.enabled {
                    if canLaunch {
                        Button("Start session…") { launchProfile = status }
                            .buttonStyle(.borderedProminent)
                            .disabled(!canChange)
                            .accessibilityIdentifier("codex-start-session")
                    } else if page == .overview {
                        Button("Manage") { navigation.selection = .client(name) }
                    } else if paused {
                        Button("View routing") { navigation.selection = .overview }
                    }
                } else if !disabled {
                    let label = conflict ? "Review…" : code ? "Connect…" : connected ? "Enable…" : "Set up profile…"
                    Button(label) { confirm(client, remove: false) }
                        .buttonStyle(.borderedProminent)
                        .disabled(!canChange || status.revision?.isEmpty != false)
                        .accessibilityIdentifier("\(name)-connection")
                }
            }
        }
    }

    private enum Tone {
        case ready, normal, attention

        var symbol: String {
            switch self {
            case .ready: return "checkmark.circle"
            case .normal: return "minus.circle"
            case .attention: return "exclamationmark.triangle"
            }
        }
        var color: Color {
            switch self {
            case .ready: return Color(nsColor: AppColors.basetenGreen)
            case .normal: return .secondary
            case .attention: return .orange
            }
        }
    }

    private func summary(_ client: ConnectionClient, status: ClientConnectionStatus) -> (title: String, detail: String, tone: Tone) {
        let code = client == .claudeCode
        if code && !status.enabled {
            return ("Disabled", "Claude Code is disabled in the gateway configuration.", .attention)
        }
        if status.state == .conflict {
            return code
                ? ("Other gateway", "Claude Code already uses a different gateway.", .attention)
                : ("Profile conflict", "A profile named baseten already exists.", .attention)
        }
        if status.state == .disconnected {
            return code
                ? ("Not connected", "Route new Claude Code sessions through Switch.", .normal)
                : ("No profile", "Use Baseten for selected Codex CLI sessions.", .normal)
        }
        if !status.enabled { return ("Profile saved", "Enable the Codex connection to use this profile.", .attention) }
        if !state.clients.contains(where: { $0.name == client.rawValue && $0.currentlyBound }) {
            return ("Waiting for gateway", "Settings saved. Check the local gateway in Overview.", .attention)
        }
        let routing = state.confirmedGlobalRoutingEnabled
        if code {
            if page != .client(.claudeCode), let issue = state.claudeModelPickerSyncError {
                return ("Connected", issue + " Retry sync in Switch’s Claude Code settings.", .attention)
            }
            return ("Connected", routing ? "New sessions use your saved model mappings."
                    : "New sessions use native Claude models while routing overrides are off.", .ready)
        }
        return ("Profile ready", routing ? "Start a Codex CLI session with the Baseten profile."
                : "Turn on routing overrides to use this profile.", .ready)
    }

    private func row<Actions: View>(
        _ name: String, title: String, detail: String, tone: Tone = .normal,
        @ViewBuilder actions: () -> Actions
    ) -> some View {
        let compact = ConnectionClient(rawValue: name).map { page == .client($0) } == true
        return HStack(spacing: 12) {
            if !compact {
                Group {
                    if name == "codex" { ClientBrandMark(clientName: name) }
                    else { Image(systemName: clientIconName(name)) }
                }
                .frame(width: 18)
                .accessibilityHidden(true)
            }
            VStack(alignment: .leading, spacing: 5) {
                let status = Label(title, systemImage: tone.symbol)
                    .font(.callout).foregroundStyle(tone.color)
                    .fixedSize(horizontal: false, vertical: true)
                if compact {
                    status
                } else {
                    let link = Button { navigation.selection = .client(name) } label: {
                        HStack(spacing: 5) {
                            Text(clientDisplayName(name)).fontWeight(.medium)
                            Image(systemName: "chevron.right").font(.caption2).foregroundStyle(.secondary)
                        }
                    }
                    .buttonStyle(.plain)
                    .fixedSize()
                    ViewThatFits(in: .horizontal) {
                        HStack(spacing: 16) { link; status }.fixedSize()
                        VStack(alignment: .leading, spacing: 4) { link; status }
                    }
                }
                if !detail.isEmpty {
                    Text(detail).font(.caption).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            Spacer(minLength: 0)
            actions().fixedSize()
        }
        .padding(14)
    }
}

private struct ConnectionConfirmation: View {
    @ObservedObject var state: BasetenSwitchState
    let change: ConnectionChange
    @Environment(\.dismiss) private var dismiss

    private var removing: Bool { change.action == .disconnect }
    private var code: Bool { change.client == .claudeCode }

    private var title: String {
        if removing { return code ? "Disconnect Claude Code?" : "Remove the Baseten profile?" }
        if code { return change.action == .replace ? "Replace the current gateway?" : "Connect Claude Code?" }
        return change.status.state == .connected ? "Enable the Baseten profile?" : "Set up the Baseten profile?"
    }

    private var message: String {
        if removing {
            return code
                ? "Switch will restore your previous connection for new Claude Code sessions. If you’ve edited your settings, Switch will remove only its own entries."
                : "Switch will remove its Codex CLI profile and restore any profile it backed up. Your default Codex settings will stay the same."
        }
        if code {
            return change.action == .replace
                ? "Claude Code already uses a different gateway. Switch will back up that setting and route new sessions through its local gateway."
                : "Switch will back up your Claude Code settings and route new sessions through its local gateway."
        }
        return change.status.state == .connected
            ? "Switch will enable the existing Baseten profile for Codex CLI."
            : "Switch will create a separate profile for Codex CLI. Your default Codex setup will stay the same."
    }

    private var confirmTitle: String {
        if removing { return code ? "Disconnect" : "Remove profile" }
        if code { return change.action == .replace ? "Replace and connect" : "Connect" }
        return change.status.state == .connected ? "Enable profile" : "Create profile"
    }

    private var model: String {
        guard let client = state.clients.first(where: { $0.name == "codex" }),
              let target = client.unmatchedNativeModel?.configuredTarget, !target.isEmpty
        else { return "Saved mapping" }
        return catalogModelDisplayLabel(target, catalog: client.modelCatalog)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Group {
                if code { Image(systemName: "terminal").font(.title2) }
                else { ClientBrandMark(clientName: "codex", size: 20) }
            }
            .frame(width: 36, height: 36)
            .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
            Text(title).font(.title3.weight(.semibold)).accessibilityAddTraits(.isHeader)
            Text(message).fixedSize(horizontal: false, vertical: true)
            if !removing {
                VStack(spacing: 0) {
                    if code {
                        connectionSummaryValue("Routing overrides", state.confirmedGlobalRoutingEnabled ? "On" : "Off")
                        Divider()
                        connectionSummaryValue("Baseten reviewer", state.claudeCodeReviewerStatus.map {
                            $0.model.isEmpty ? "Off" : "On (saved)"
                        } ?? "Unchanged")
                    } else {
                        connectionSummaryValue("Profile", "baseten")
                        Divider()
                        connectionSummaryValue("Model", model)
                    }
                }
                .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 9))
                .overlay {
                    RoundedRectangle(cornerRadius: 9).stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                }
            }
            if code {
                Text(removing
                    ? "Switch keeps your model mappings. Claude Desktop and Codex stay as they are."
                    : "This enables deferred tool loading and attribution. Existing sessions stay as they are.")
                    .font(.callout).foregroundStyle(.secondary)
            } else if !removing {
                Text("Only new sessions started with this profile use Switch.")
                    .font(.callout).foregroundStyle(.secondary)
                if change.enablesListener {
                    Text("Enabling the Codex connection may briefly interrupt active Claude Code requests.")
                        .foregroundStyle(.orange)
                }
            }
            if !state.canApply(change) {
                Text("Settings changed. Cancel and review the connection again.").foregroundStyle(.orange)
            }
            HStack {
                Spacer()
                Button("Cancel", role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(confirmTitle, role: removing ? .destructive : nil) {
                    state.requestConnection(change)
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(!state.canApply(change))
                .accessibilityIdentifier("confirm-\(change.client.rawValue)-\(change.action.rawValue)")
            }
        }
        .fixedSize(horizontal: false, vertical: true)
        .padding(24)
        .frame(width: 440)
    }
}

func connectionSummaryValue(_ label: String, _ text: String) -> some View {
    HStack(alignment: .firstTextBaseline) {
        Text(label).foregroundStyle(.secondary)
        Spacer(minLength: 12)
        Text(text).fontWeight(.medium).multilineTextAlignment(.trailing)
    }
    .padding(12)
}
