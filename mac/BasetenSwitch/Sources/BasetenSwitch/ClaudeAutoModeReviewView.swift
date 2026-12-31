import AppKit
import SwiftUI

struct ClaudeCodeReviewerStatus: Decodable {
    let model: String
    let connected: Bool
    let routingEnabled: Bool
    let settingsPending: Bool
    let serverReview: Bool?

    var canUpgradeReview: Bool {
        model == claudeReviewerPreset && serverReview == false && connected && routingEnabled
    }
}

enum ClaudeReviewOutcome {
    case reviewed, failed
}

extension RequestItem {
    var claudeReviewOutcome: ClaudeReviewOutcome? {
        // A failed review can arrive with a successful model response.
        if let review = autoModeReview {
            let failed = review.decisions.contains {
                $0.reason == .reviewerUnavailable || $0.reason == .invalidReview
            }
            return failed ? .failed : .reviewed
        }
        guard requestClassification?.isClaudeAutoPermissionCheck == true,
              requestClassification?.routingAction == "baseten",
              servedModel == claudeReviewerPreset else { return nil }
        return isError ? .failed : .reviewed
    }
}

struct ClaudeSettingsView: View {
    @ObservedObject var state: BasetenSwitchState
    @ObservedObject var requests: RequestsStore
    let isPreview: Bool
    let navigation: RouterWindowNavigation
    let viewRequests: () -> Void
    let takeReviewerEntry: () -> String?

    @State private var reviewerConfirmation: RoutingToken?

    private var code: ClaudeCodeReviewerStatus? { state.claudeCodeReviewerStatus }
    private var desktop: ClaudeDesktopStatus? { state.claudeDesktopStatus }
    private var canChange: Bool { !isPreview && state.canMutateClaudeDesktop }
    private var codeEnabled: Bool { code?.model == claudeReviewerPreset }
    private var desktopEnabled: Bool { desktop?.autoModeReviewer?.model == claudeReviewerPreset }
    private let separateReviewDetail = "Claude receives proposed actions first, then asks Flash to check them."
    private let failedReviewDetail = "The last review failed. Check the tool result in Claude."

    var body: some View {
        ScrollViewReader { scroll in
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    Text("Claude").font(.title2.weight(.semibold))
                    VStack(alignment: .leading, spacing: 10) {
                        Text("Connections").font(.headline)
                        ClientConnections(state: state, page: .claude, isPreview: isPreview, navigation: navigation)
                    }
                    VStack(alignment: .leading, spacing: 6) {
                        Label("Auto mode review", systemImage: "checkmark.shield")
                            .font(.headline)
                        Text("With server review, Switch checks tool actions before they reach Claude. Some actions can run without a check.")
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
        let failed = lastReviewFailed(client: "claude-code")
        let disabledReason = codeToggleDisabledReason(custom: custom)
        return reviewerRow(
            clientName: "claude-code",
            title: "Claude Code",
            detail: disabledReason ?? codeDetail(failed: failed),
            attention: code?.settingsPending == true || codeEnabled && failed,
            enabled: code == nil ? nil : codeEnabled,
            canToggle: disabledReason == nil,
            offerServerReview: code?.canUpgradeReview == true,
            identifier: "claude-code-reviewer-opt-in",
            set: state.requestClaudeCodeReviewer
        ) {
            if state.savingClaudeCodeReviewer {
                ProgressView().controlSize(.small)
            } else if code?.settingsPending == true && code?.canUpgradeReview != true {
                Button("Retry") { state.requestClaudeCodeReviewer(codeEnabled) }
                    .disabled(disabledReason != nil || codeEnabled
                        && (code?.connected != true || code?.routingEnabled != true))
            } else if codeEnabled && code?.routingEnabled == true && failed {
                Button("View requests", action: viewRequests)
            }
        }
    }

    private func codeToggleDisabledReason(custom: Bool) -> String? {
        if isPreview { return "Reviewer settings are read-only in this preview." }
        if state.savingClaudeCodeReviewer { return "Saving the Claude Code reviewer…" }
        guard let code else { return "Waiting for Claude Code settings from Switch." }
        if custom { return "A custom reviewer is configured in the gateway." }
        if !codeEnabled {
            if !code.connected { return "Connect Claude Code above to enable review." }
            if !code.routingEnabled { return "Turn on Routing Overrides in Overview to enable review." }
        }
        if state.hasAnyConfigMutation { return "Switch is applying another settings change." }
        if !canChange {
            return state.routingMutationDisabledReason ?? "Switch is waiting for the local gateway."
        }
        return nil
    }

    private func codeDetail(failed: Bool) -> String {
        guard let code else { return "Waiting for Claude Code settings from Switch." }
        if !code.connected { return "Reconnect Claude Code to use the saved reviewer." }
        if !code.routingEnabled { return "Turn on Routing Overrides to use the saved reviewer." }
        if code.settingsPending {
            return code.canUpgradeReview
                ? "Settings are out of sync. Use server review to update them."
                : "Claude Code settings are out of sync."
        }
        if !codeEnabled { return "Turn on the Baseten reviewer for new sessions." }
        if failed { return failedReviewDetail }
        if code.canUpgradeReview { return separateReviewDetail }
        if code.serverReview == true {
            return "New sessions use server review when supported. Restart only the open sessions you want to update."
        }
        return "New sessions use Flash. Restart only the open sessions you want to update."
    }

    private var desktopProfile: (matches: Bool, serverReview: Bool?) {
        guard let desktop, desktop.gatewayReady else { return (false, nil) }
        let store = ClaudeDesktopConfigurationStore(
            configurationName: state.variant.channel == .stable ? "Baseten Switch" : "Baseten Switch Preview")
        let connection = desktop.connectionSettings
        let version = connection.serverReviewEligible ? SystemClaudeDesktopApplication().installation()?.version : nil
        return (store.isConfigured(connection: connection, appVersion: version),
                connection.serverReviewPreference(appVersion: version))
    }

    private var desktopRow: some View {
        let custom = desktop?.autoModeReviewer != nil && !desktopEnabled
        let needsModel = desktop?.enableReviewer == .addModelAndEnableReviewer && !custom
        let configured = desktop?.configured == true
        let failed = lastReviewFailed(client: "claude-desktop")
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
            detail = "You can turn on review before applying your Desktop changes."
        }
        else if applyNeeded && profile.serverReview == false {
            detail = "You can switch to server review before applying your Desktop changes."
        }
        else if applyNeeded && profile.serverReview == true {
            detail = "Saved in Switch. Restart Claude Desktop to use server review."
        }
        else if applyNeeded { detail = "Apply your changes and restart Claude Desktop." }
        else if needsModel { detail = "Switch will ask before adding GLM-5.3-Flash to your Desktop models." }
        else if !desktopEnabled { detail = "Flash review is off for the Code tab." }
        else if failed { detail = failedReviewDetail }
        else if profile.serverReview == false { detail = separateReviewDetail }
        else if profile.serverReview == true { detail = "Server review is enabled in the Desktop profile." }
        else { detail = "Claude Desktop requests reviews separately." }

        return reviewerRow(
            clientName: "claude-desktop",
            title: "Claude Desktop · Code tab",
            detail: detail,
            attention: applyNeeded || desktopEnabled && failed,
            enabled: desktop == nil ? nil : desktopEnabled,
            canToggle: canEdit,
            offerServerReview: profile.serverReview == false,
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
            } else if !custom && desktopEnabled && failed && !applyNeeded {
                Button("View requests", action: viewRequests)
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

    private func lastReviewFailed(client: String) -> Bool {
        guard !requests.isStale, requests.filter == .all else { return false }
        let since = state.claudeReviewerChangeStartedAt[client] ?? .distantPast
        for item in requests.snapshot?.items ?? [] where item.client == client && item.completedAt >= since {
            if let outcome = item.claudeReviewOutcome { return outcome == .failed }
        }
        return false
    }

    private func reviewerRow<Action: View>(
        clientName: String, title: String, detail: String, attention: Bool, enabled: Bool?,
        canToggle: Bool, offerServerReview: Bool, identifier: String, set: @escaping (Bool) -> Void,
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
                    if enabled == true && canToggle && offerServerReview {
                        Button("Use server review") { set(true) }
                            .buttonStyle(.link)
                            .controlSize(.small)
                            .accessibilityLabel("Use server review for \(title)")
                            .accessibilityIdentifier("\(clientName)-use-server-review")
                    }
                    action().controlSize(.small)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if let enabled {
                HStack(spacing: 6) {
                    Button(enabled ? "On" : "Off") { set(!enabled) }
                        .buttonStyle(.plain)
                        .font(.caption).foregroundStyle(.secondary)
                        .focusable(false)
                        .accessibilityHidden(true)
                    Toggle(title, isOn: Binding(get: { enabled }, set: set))
                        .toggleStyle(.switch)
                        // Animating a settings readback can re-enter SwiftUI layout from NSSwitch.
                        .transaction { $0.disablesAnimations = true }
                        .labelsHidden()
                        .controlSize(.small)
                        .accessibilityHint(Text(detail))
                        .accessibilityIdentifier(identifier)
                }
                .disabled(!canToggle)
            }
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
