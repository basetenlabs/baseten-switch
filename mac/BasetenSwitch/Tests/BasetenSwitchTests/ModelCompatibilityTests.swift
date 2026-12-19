import XCTest
@testable import BasetenSwitch

final class ModelCompatibilityTests: XCTestCase {
    private func live(_ slug: String, incompatible: Bool? = nil, context: Int? = nil) -> LiveModelCatalogEntry {
        var row: [String: Any] = ["slug": slug, "display_name": slug]
        row["coding_incompatible"] = incompatible
        row["context_tokens"] = context
        return LiveModelCatalogEntry(dict: row)!
    }

    func testCompatibilityChangeAfterCatalogLoadShowsPickerError() {
        let json = #"{"ok":false,"error":{"code":"model_coding_incompatible","retryable":false,"message":"Choose another model."}}"#
        let failure = ClaudeModelPickerEligibilityFailure(json: json, status: 1)
        XCTAssertEqual(failure?.message, "Choose another model.")
    }

    func testSharedPickerPolicyKeepsUnknownAndLowContextForRoutes() {
        let live = [
            live("example/incompatible", incompatible: true),
            live("example/compatible", incompatible: false),
            live("example/unknown"),
            live("example/low", context: 199_999),
            live("example/boundary", context: 200_000),
            live("example/zero", context: 0),
        ]
        let routes = projectModelCatalog(configured: [], liveState: .ready(live))
        XCTAssertEqual(routes.selectable.map(\.slug), live.dropFirst().map(\.slug))
        let claude = projectClaudeModelPicker(status: nil, liveState: .ready(live))
        XCTAssertEqual(Set(claude.availableToAdd.map(\.slug)), [
            "example/compatible", "example/unknown", "example/boundary", "example/zero",
        ])
    }

    func testSavedIncompatibleAndLowContextClaudeRowsRemainRemovable() throws {
        let rows: [[String: Any]] = ["incompatible", "low"].map {
            ["alias": "saved-\($0)", "slug": "example/\($0)", "label": $0,
             "description": "Saved model", "context_tokens": 32_000]
        }
        let saved = try XCTUnwrap(ClaudeModelPickerStatus(dict: ["enabled": true, "models": rows]))
        let models = [live("example/incompatible", incompatible: true),
                      live("example/low", context: 32_000), live("example/new")]
        let projection = projectClaudeModelPicker(status: saved, liveState: .ready(models))
        XCTAssertEqual(projection.configured, saved.models)
        XCTAssertEqual(projection.availableToAdd.map(\.slug), ["example/new"])
        let remaining = try XCTUnwrap(ClaudeModelPickerStatus(dict: ["enabled": true, "models": [rows[1]]]))
        let afterRemoval = projectClaudeModelPicker(status: remaining, liveState: .ready(models))
        XCTAssertEqual(afterRemoval.configured.map(\.slug), ["example/low"])
        XCTAssertEqual(afterRemoval.availableToAdd.map(\.slug), ["example/new"])
    }

    func testSavedIncompatibleRouteSelectionsKeepMenuTagsAcrossSurfaces() throws {
        let slug = "example/legacy"
        let catalog = projectModelCatalog(configured: [], liveState: .ready([
            live(slug, incompatible: true), live("example/new"),
        ])).selectable
        let client = try XCTUnwrap(ClientStatus(dict: [
            "name": "codex", "subagent_routing": "baseten", "subagent_model": slug,
            "unmatched_native_model": ["configured_target": slug],
        ]))
        let family = try XCTUnwrap(FamilyEntry(dict: [
            "family": "sonnet", "configured_source": "explicit", "configured_target": slug,
        ]))
        XCTAssertEqual(codexRoutePickerSelection(client, catalog: catalog), .custom(slug))
        XCTAssertEqual(familyPickerSelection(family, catalog: catalog), .custom(slug))
        XCTAssertEqual(subagentPickerSelection(client, catalog: catalog), .custom(slug))
        XCTAssertEqual(catalog.map(\.slug), ["example/new"])
        XCTAssertNotNil(codexRouteChoice(.catalog("example/new"), catalog: catalog))
        XCTAssertNotNil(familyChoice(.native, catalog: catalog))
        XCTAssertNotNil(subagentChoice(.useClaudeCodeModel, catalog: catalog))
    }
}
