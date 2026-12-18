import AppKit
import SwiftUI

struct ClaudeCodeReviewerStatus: Decodable {
    let model: String
    let connected: Bool
    let routingEnabled: Bool
    let settingsPending: Bool
    let serverReview: Bool?

    var standaloneOnly: Bool { model == claudeReviewerPreset && serverReview == false }
}

struct ClaudeSettingsView: View {
    @ObservedObject var state: BasetenSwitchState
    @ObservedObject var requests: RequestsStore
    let isPreview: Bool
    let openDesktopSetup: () -> Void
    let viewRequests: () -> Void
    let takeReviewerEntry: () -> String?

    @State private var showsRestartHelp = false
    @State private var reviewerConfirmation: RoutingToken?

    private var code: ClaudeCodeReviewerStatus? { state.claudeCodeReviewerStatus }
    private var desktop: ClaudeDesktopStatus? { state.claudeDesktopStatus }
    private var canChange: Bool { !isPreview && state.canMutateClaudeDesktop }
    private var codeEnabled: Bool { code?.model == claudeReviewerPreset }
    private var desktopEnabled: Bool { desktop?.autoModeReviewer?.model == claudeReviewerPreset }
    private let standaloneDetail = "Using standalone review. Turn this off and back on to enable server review on supported Baseten requests."

    var body: some View {
        ScrollViewReader { scroll in
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    Text("Claude").font(.title2.weight(.semibold))
                    VStack(alignment: .leading, spacing: 6) {
                        Label("Auto mode review", systemImage: "checkmark.shield")
                            .font(.headline)
                        Text("Claude decides which actions to send for review. Some actions can run without a review.")
                            .font(.callout).foregroundStyle(.secondary)
                        HStack(alignment: .firstTextBaseline, spacing: 6) {
                            Text("Reviewer").foregroundStyle(.secondary)
                            Text("GLM-5.3-Flash via Baseten (experimental)").fontWeight(.semibold)
                        }
                        .font(.callout)
                    }

                    if let error = state.lastError ?? state.claudeDesktopStatusError {
                        warningBanner(error, symbol: "exclamationmark.triangle.fill", color: .orange)
                    }
                    VStack(spacing: 0) {
                        codeRow
                        Divider()
                        desktopRow
                    }
                    .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 9))
                    .overlay {
                        RoundedRectangle(cornerRadius: 9)
                            .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                            .allowsHitTesting(false)
                    }
                    Text("Review requests can send tool inputs and session context to Baseten and add inference usage and latency.")
                        .font(.caption).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(28)
                .frame(maxWidth: 760, alignment: .leading)
                .frame(maxWidth: .infinity, alignment: .topLeading)
            }
            .accessibilityIdentifier("claude-auto-mode-review")
            .task {
                if let client = takeReviewerEntry() {
                    await Task.yield()
                    scroll.scrollTo(client, anchor: .center)
                }
                guard !isPreview else { return }
                while !Task.isCancelled {
                    state.requestClaudeDesktopStatusRefresh()
                    await state.refreshClaudeCodeReviewerStatus()
                    await state.waitForClaudeDesktopStatusRefresh()
                    do { try await Task.sleep(nanoseconds: 5_000_000_000) } catch { return }
                }
            }
        }
    }

    private var codeRow: some View {
        let custom = code.map { !$0.model.isEmpty && $0.model != claudeReviewerPreset } == true
        let review = latestReview(client: "claude-code")
        let disabledReason = codeToggleDisabledReason(custom: custom)
        return reviewerRow(
            clientName: "claude-code",
            title: "Claude Code",
            detail: disabledReason ?? codeDetail(review: review),
            attention: code?.settingsPending == true || codeEnabled && review?.isError == true,
            enabled: codeEnabled,
            canToggle: disabledReason == nil,
            identifier: "claude-code-reviewer-opt-in",
            set: state.requestClaudeCodeReviewer
        ) {
            if state.savingClaudeCodeReviewer {
                ProgressView().controlSize(.small)
            } else if code?.settingsPending == true {
                Button(code?.standaloneOnly == true ? "Enable server review" : "Retry") { state.requestClaudeCodeReviewer(codeEnabled) }
                    .disabled(!canChange || codeEnabled
                        && (code?.connected != true || code?.routingEnabled != true))
            } else if codeEnabled && code?.routingEnabled == true {
                if review?.isError == true {
                    Button("View requests", action: viewRequests)
                } else if review == nil {
                    Button("How to restart") { showsRestartHelp = true }
                        .popover(isPresented: $showsRestartHelp) {
                            Text("Exit the current Claude Code session and open a new one to load the saved reviewer.")
                                .frame(width: 245, alignment: .leading)
                                .padding(16)
                        }
                }
            }
        }
    }

    private func codeToggleDisabledReason(custom: Bool) -> String? {
        if isPreview { return "Reviewer settings are read-only in this preview." }
        if state.savingClaudeCodeReviewer { return "Saving the Claude Code reviewer…" }
        guard let code else { return "Waiting for Claude Code settings from Switch." }
        if custom { return "A custom reviewer is configured in the gateway." }
        if !codeEnabled {
            if !code.connected { return "Claude Code is disconnected. Run baseten-switch claude on in Terminal." }
            if !code.routingEnabled { return "Routing Overrides are off. Turn them on in the Switch menu to enable review." }
        }
        if state.hasAnyConfigMutation { return "Switch is applying another settings change." }
        if !canChange {
            return state.routingMutationDisabledReason ?? "Switch is waiting for the local gateway."
        }
        return nil
    }

    private func codeDetail(review: RequestItem?) -> String {
        guard let code else { return "Waiting for Claude Code settings from Switch." }
        if !code.connected { return "Reconnect Claude Code to use the saved reviewer." }
        if !code.routingEnabled { return "Turn on Routing Overrides to use the saved reviewer." }
        if code.standaloneOnly && code.settingsPending {
            return "Syncing these settings will enable server review on supported Baseten requests."
        }
        if code.settingsPending { return "Claude Code settings need to be synchronized." }
        if !codeEnabled { return "Uses Claude Code’s configured review settings." }
        if code.standaloneOnly && review?.isError != true { return standaloneDetail }
        return reviewDetail(review) ?? "Restart the Claude Code session to apply."
    }

    private var desktopProfile: (matches: Bool, standaloneOnly: Bool) {
        guard let desktop, desktop.gatewayReady else { return (false, false) }
        let store = ClaudeDesktopConfigurationStore(
            configurationName: state.variant.channel == .stable ? "Baseten Switch" : "Baseten Switch Preview")
        let connection = desktop.connectionSettings
        let version = connection.serverReviewEligible ? SystemClaudeDesktopApplication().installation()?.version : nil
        return (store.isConfigured(connection: connection, appVersion: version),
                connection.serverReviewPreference(appVersion: version) == false)
    }

    private var desktopRow: some View {
        let custom = desktop?.autoModeReviewer != nil && !desktopEnabled
        let needsModel = desktop?.enableReviewer == .addModelAndEnableReviewer && !custom
        let configured = desktop?.configured == true
        let review = latestReview(client: "claude-desktop")
        let pending = state.pendingClaudeDesktop?.kind.isReviewerChange == true
        let ready = desktop?.gatewayReady == true && state.claudeDesktopStatusError == nil
        let profile = desktopProfile
        let applyNeeded = ready && !profile.matches
        let canEdit = canChange && !custom && ready
        let detail: String
        if pending { detail = "Saving the Claude Desktop reviewer…" }
        else if desktop == nil { detail = "Checking Claude Desktop settings…" }
        else if custom { detail = "A custom reviewer is configured in the gateway." }
        else if !configured { detail = "Connect Claude Desktop to Switch to use this reviewer." }
        else if !ready { detail = "Waiting for the Claude Desktop gateway. Refresh to check again." }
        else if state.hasAnyConfigMutation { detail = "Switch is applying another settings change." }
        else if !canChange {
            detail = state.claudeModelPickerMutationDisabledReason ?? "Switch is waiting for the local gateway."
        }
        else if applyNeeded && needsModel {
            detail = "Desktop has pending changes. You can turn on review before applying them."
        }
        else if applyNeeded { detail = "Saved in Switch. Apply the setting and restart Claude Desktop to use it." }
        else if needsModel { detail = "Switch will ask before adding GLM-5.3-Flash to your Desktop models." }
        else if !desktopEnabled { detail = "Uses the generated profile’s default review settings." }
        else if profile.standaloneOnly && review?.isError != true { detail = standaloneDetail }
        else { detail = reviewDetail(review) ?? "Reviewer configured in the applied profile." }

        return reviewerRow(
            clientName: "claude-desktop",
            title: "Claude Desktop · Code tab",
            detail: detail,
            attention: applyNeeded || desktopEnabled && review?.isError == true,
            enabled: desktopEnabled,
            canToggle: canEdit,
            identifier: "claude-desktop-reviewer-opt-in",
            set: { enabled in
                if enabled && needsModel {
                    reviewerConfirmation = state.desktopReviewerAdditionToken
                } else {
                    state.requestClaudeDesktop(.reviewer(enabled))
                }
            }
        ) {
            if pending {
                ProgressView().controlSize(.small)
            } else if !custom {
                if !configured {
                    Button("Set up…") { openDesktopSetup() }
                        .disabled(isPreview || desktop == nil)
                } else if applyNeeded {
                    Button("Apply and restart…") { openDesktopSetup() }.disabled(isPreview || state.hasAnyConfigMutation)
                } else if desktopEnabled && review?.isError == true {
                    Button("View requests", action: viewRequests)
                }
            }
        }
        .sheet(isPresented: Binding(
            get: { reviewerConfirmation != nil },
            set: { if !$0 { reviewerConfirmation = nil } }
        )) {
            if let token = reviewerConfirmation {
                DesktopReviewerConfirmation(state: state, token: token)
            }
        }
    }

    private func latestReview(client: String) -> RequestItem? {
        guard !requests.isStale, requests.filter == .all else { return nil }
        return requests.snapshot?.items.first {
            $0.client == client && $0.requestClassification?.routingAction == "baseten"
                && $0.servedModel == claudeReviewerPreset
                && $0.completedAt >= (state.claudeReviewerChangeStartedAt[client] ?? .distantPast)
        }
    }

    private func reviewDetail(_ review: RequestItem?) -> String? {
        guard let review else { return nil }
        return review.isError
            ? "Reviewer unavailable. Check the tool result in Claude."
            : "Review response received."
    }

    private func reviewerRow<Action: View>(
        clientName: String, title: String, detail: String, attention: Bool, enabled: Bool,
        canToggle: Bool, identifier: String, set: @escaping (Bool) -> Void,
        @ViewBuilder action: () -> Action
    ) -> some View {
        HStack(alignment: .center, spacing: 12) {
            HStack(alignment: .top, spacing: 10) {
                Image(systemName: clientIconName(clientName))
                    .foregroundStyle(.secondary)
                    .frame(width: 16)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 5) {
                    Text(title).font(.callout.weight(.semibold))
                    Text(detail)
                        .font(.caption)
                        .foregroundStyle(attention ? Color.orange : Color.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            action().controlSize(.small)
            HStack(spacing: 6) {
                Button(enabled ? "On" : "Off") { set(!enabled) }
                    .buttonStyle(.plain)
                    .font(.caption).foregroundStyle(.secondary)
                    .focusable(false)
                    .accessibilityHidden(true)
                Toggle(title, isOn: Binding(get: { enabled }, set: set))
                    .toggleStyle(.switch)
                    .labelsHidden()
                    .controlSize(.small)
                    .accessibilityHint(Text(detail))
                    .accessibilityIdentifier(identifier)
            }
            .disabled(!canToggle)
        }
        .help(detail)
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .frame(minHeight: 65)
        .id(clientName)
    }
}

private struct DesktopReviewerConfirmation: View {
    @ObservedObject var state: BasetenSwitchState
    let token: RoutingToken
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let current = state.desktopReviewerAdditionToken == token
        let issue = state.desktopReviewerModelIssue
        VStack(alignment: .leading, spacing: 16) {
            Text("Add GLM-5.3-Flash and enable review?")
                .font(.title3.weight(.semibold))
                .accessibilityAddTraits(.isHeader)
            Text("Switch will add GLM-5.3-Flash to the end of your Claude Desktop model list and use it to review tool actions in the Code tab. Your coding model will stay the same.")
                .fixedSize(horizontal: false, vertical: true)
            if !current {
                Text("Claude Desktop settings changed. Cancel and try again.")
                    .foregroundStyle(.orange)
            } else if let issue {
                HStack {
                    if state.modelCatalogIsRefreshing {
                        ProgressView().controlSize(.small)
                    }
                    Text(issue).font(.callout).fixedSize(horizontal: false, vertical: true)
                    if !state.modelCatalogIsRefreshing {
                        Spacer()
                        Button("Refresh models") { state.requestModelCatalogRefresh() }
                    }
                }
            }
            HStack {
                Spacer()
                Button("Cancel", role: .cancel) { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button("Add and enable") {
                    state.confirmDesktopReviewerAddition(for: token)
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(!current || issue != nil)
            }
        }
        .padding(20)
        .frame(width: 440)
        .onAppear {
            if current && issue != nil && !state.modelCatalogIsRefreshing {
                state.requestModelCatalogRefresh()
            }
        }
    }
}

let claudeReviewerPreset = "zai-org/GLM-5.3-Flash"
