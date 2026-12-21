import AppKit
import SwiftUI

enum CodexSession {
    private static let profile = "--profile baseten"
    static let command = "codex \(profile)"

    enum LaunchError: Error {
        case profileChanged
    }

    @MainActor
    static func launch(
        in folder: URL,
        validateProfile: @MainActor () async -> Bool,
        open: (URL) async throws -> Void
    ) async throws {
        guard folder.isFileURL, try folder.resourceValues(forKeys: [.isDirectoryKey]).isDirectory == true else {
            throw CocoaError(.fileReadUnsupportedScheme)
        }

        guard await validateProfile() else { throw LaunchError.profileChanged }

        // Terminal opens this file, so the selected path never becomes interactive input.
        // Resolve the user's CLI before entering a potentially untrusted project directory.
        let script = """
        #!/bin/sh
        /bin/rm -f "$0"
        export CODEX_HOME=\(shellQuote(NSHomeDirectory() + "/.codex"))
        binary=$(command -v codex)
        case "$binary" in
            /*) ;;
            *) echo "Install Codex CLI and make it available in Terminal." >&2; exit 1 ;;
        esac
        cd -P -- \(shellQuote(folder.path)) || exit 1
        exec "$binary" \(profile)

        """
        let file = FileManager.default.temporaryDirectory
            .appendingPathComponent("Codex-\(UUID().uuidString).command")
        let fd = Darwin.open(file.path, O_CREAT | O_EXCL | O_WRONLY | O_CLOEXEC, S_IRWXU)
        guard fd >= 0 else { throw CocoaError(.fileWriteUnknown) }
        do {
            let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
            try handle.write(contentsOf: Data(script.utf8))
            try handle.close()
            try await open(file)
        } catch {
            try? FileManager.default.removeItem(at: file)
            throw error
        }
    }
}

struct CodexSessionSheet: View {
    let validateProfile: @MainActor () async -> Bool

    @Environment(\.dismiss) private var dismiss
    @State private var folder: URL?
    @State private var opening = false
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            ClientBrandMark(clientName: "codex", size: 20)
                .padding(8).background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
            Text("Start a Codex session?")
                .font(.title3.weight(.semibold))
                .accessibilityAddTraits(.isHeader)
            Text("Open Terminal in the selected folder with the Baseten profile.")
                .fixedSize(horizontal: false, vertical: true)
            VStack(spacing: 0) {
                HStack {
                    Label(folder?.path ?? "Project folder", systemImage: "folder")
                        .lineLimit(1).truncationMode(.middle)
                        .help(folder?.path ?? "Choose a project folder")
                    Spacer()
                    Button(folder == nil ? "Choose…" : "Change…", action: chooseFolder)
                        .buttonStyle(.link)
                        .accessibilityLabel("Choose project folder")
                }
                .padding(12)
                Divider()
                Label(CodexSession.command, systemImage: "terminal")
                    .font(.system(.callout, design: .monospaced))
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(12)
            }
            .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 9))
            .overlay {
                RoundedRectangle(cornerRadius: 9)
                    .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                    .allowsHitTesting(false)
            }
            Text("This profile applies only to the new session.")
                .font(.callout).foregroundStyle(.secondary)
            if let error {
                warningBanner(error, symbol: "exclamationmark.triangle.fill", color: .orange)
            }
            HStack {
                Spacer()
                Button("Cancel", role: .cancel) { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button(opening ? "Opening…" : "Open in Terminal", action: start)
                    .keyboardShortcut(.defaultAction)
                    .disabled(folder == nil)
            }
        }
        .disabled(opening)
        .interactiveDismissDisabled(opening)
        .padding(24)
        .frame(width: 440)
    }

    private func chooseFolder() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.directoryURL = folder
        panel.prompt = "Choose"
        panel.begin { response in
            guard response == .OK, let url = panel.url else { return }
            folder = url
            error = nil
        }
    }

    private func start() {
        guard let folder, !opening else { return }
        error = nil
        opening = true
        Task { @MainActor in
            defer { opening = false }
            do {
                try await CodexSession.launch(in: folder, validateProfile: validateProfile) { file in
                    let terminal = URL(fileURLWithPath: "/System/Applications/Utilities/Terminal.app")
                    let configuration = NSWorkspace.OpenConfiguration()
                    configuration.addsToRecentItems = false
                    _ = try await NSWorkspace.shared.open([file], withApplicationAt: terminal, configuration: configuration)
                }
                dismiss()
            } catch CodexSession.LaunchError.profileChanged {
                self.error = "The Codex profile or routing changed. Cancel and check your settings."
            } catch {
                self.error = "Couldn’t open the session. Check the folder or run the command above in Terminal."
            }
        }
    }
}
