import SwiftUI

/// The quick tutorial's content: manually paged cards rendering
/// TutorialPage's pure content model (macOS has no paged TabView
/// style, so paging is explicit: clickable dots plus Previous/Next),
/// and a bottom bar holding the persisted "show on startup" toggle
/// and the dismiss button.
///
/// Presented by TutorialWindowController (AppKit-owned, like the About
/// window) at launch when TutorialLaunch allows it, and on demand from
/// Settings. The toggle writes the same UserDefaults key the launch
/// decision reads, so opting out here takes effect on the next start.
struct TutorialView: View {
    /// The persisted opt-out — the same key TutorialLaunch reads at
    /// launch; absent means show, so the default here is true.
    @AppStorage(TutorialLaunch.defaultsKey) private var showOnStartup = true
    /// Fired by the dismiss button; the window controller closes its
    /// window. Injectable so the view stays testable in isolation.
    var onDismiss: () -> Void = {}

    @State private var pageIndex = 0

    private var pages: [TutorialPage] { TutorialPage.all }

    var body: some View {
        VStack(spacing: 0) {
            pageView(pages[pageIndex])
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .animation(.easeInOut(duration: 0.2), value: pageIndex)

            Divider()

            // Paging controls: dots jump directly, arrows step.
            HStack(spacing: 12) {
                Button {
                    guard pageIndex > 0 else { return }
                    pageIndex -= 1
                } label: {
                    Image(systemName: "chevron.left")
                }
                .disabled(pageIndex == 0)
                .help("Previous page")

                HStack(spacing: 6) {
                    ForEach(pages.indices, id: \.self) { index in
                        Button {
                            pageIndex = index
                        } label: {
                            Circle()
                                .fill(index == pageIndex
                                      ? DesignSystem.accent
                                      : Color.primary.opacity(0.2))
                                .frame(width: 8, height: 8)
                                .contentShape(Circle())
                                .overlay {
                                    Circle()
                                        .fill(Color.clear)
                                        .frame(width: 20, height: 20)
                                }
                        }
                        .buttonStyle(.plain)
                        .help(pages[index].title)
                        .accessibilityLabel("Page \(index + 1): \(pages[index].title)")
                        .accessibilityAddTraits(index == pageIndex ? [.isSelected] : [])
                    }
                }

                Button {
                    guard pageIndex < pages.count - 1 else { return }
                    pageIndex += 1
                } label: {
                    Image(systemName: "chevron.right")
                }
                .disabled(pageIndex == pages.count - 1)
                .help("Next page")
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 8)

            Divider()

            HStack(spacing: 12) {
                Toggle("Show this window when Extmover starts", isOn: $showOnStartup)
                    .font(.caption)
                    .toggleStyle(.checkbox)
                    .help("Turn off to stop the tutorial opening at every launch. You can reopen it anytime from Settings.")
                Spacer()
                Button("Got it") {
                    onDismiss()
                }
                .keyboardShortcut(.defaultAction)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
        }
        .frame(width: 520, height: 400)
    }

    private func pageView(_ page: TutorialPage) -> some View {
        VStack(spacing: 16) {
            Spacer(minLength: 0)
            Image(systemName: page.icon)
                .font(.system(size: 44))
                .foregroundStyle(DesignSystem.accent)
                .frame(height: 56)
            Text(page.title)
                .font(DesignSystem.display(19))
                .multilineTextAlignment(.center)
            VStack(alignment: .leading, spacing: 10) {
                ForEach(Array(page.bullets.enumerated()), id: \.offset) { _, bullet in
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "checkmark.circle.fill")
                            .font(.caption)
                            .foregroundStyle(DesignSystem.accent)
                        Text(bullet)
                            .font(.callout)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }
            .frame(maxWidth: 420)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 32)
        .padding(.vertical, 24)
        .accessibilityElement(children: .contain)
        .accessibilityLabel("\(page.title). \(page.bullets.joined(separator: " "))")
    }
}
