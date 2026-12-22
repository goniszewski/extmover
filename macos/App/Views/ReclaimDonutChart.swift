import SwiftUI

/// One annular sector of the donut: outer arc forward, inner arc back.
/// Angles are SwiftUI `Angle`s; 0° points east and positive angles run
/// counter-clockwise, so callers start at -.degrees(90) to begin at
/// the top.
struct DonutSegmentShape: Shape {
    var startAngle: Angle
    var endAngle: Angle
    /// Inner radius as a fraction of the outer radius (the hole size).
    var innerRadiusRatio: CGFloat = 0.62

    func path(in rect: CGRect) -> Path {
        let center = CGPoint(x: rect.midX, y: rect.midY)
        let outer = min(rect.width, rect.height) / 2
        let inner = outer * innerRadiusRatio
        var path = Path()
        path.addArc(center: center, radius: outer,
                    startAngle: startAngle, endAngle: endAngle, clockwise: false)
        path.addArc(center: center, radius: inner,
                    startAngle: endAngle, endAngle: startAngle, clockwise: true)
        path.closeSubpath()
        return path
    }
}

/// The headline card's interactive donut: used space on this Mac split
/// into "safe to relocate" (accent) and the rest (muted). Hovering a
/// slice grows it slightly and shows a tooltip with exact bytes and
/// share; clicking the reclaimable slice runs `onSelectReclaimable`
/// (the dashboard scrolls to the suggestions list). The hole carries
/// the reclaimable share as a localized percentage.
struct ReclaimDonutChart: View {
    let slices: [DonutSlice]
    var onSelectReclaimable: (() -> Void)?

    @State private var hoveredID: String?

    private let diameter: CGFloat = 132

    var body: some View {
        ZStack {
            ForEach(Array(slices.enumerated()), id: \.element.id) { index, slice in
                let start = startAngle(before: index)
                let end = start + .degrees(slice.fraction * 360)
                DonutSegmentShape(startAngle: start, endAngle: end)
                    .fill(color(for: slice))
                    .scaleEffect(hoveredID == slice.id ? 1.06 : 1.0)
                    .animation(.easeOut(duration: 0.15), value: hoveredID)
                    .onHover { hovering in
                        if hovering { hoveredID = slice.id }
                        else if hoveredID == slice.id { hoveredID = nil }
                    }
                    .help(tooltip(for: slice))
                    .onTapGesture {
                        if slice.id == DonutSplit.reclaimableID {
                            onSelectReclaimable?()
                        }
                    }
                    .accessibilityLabel(accessibilityLabel(for: slice))
            }

            // The hole: reclaimable share of used space. Not hittable,
            // so hovers near the center still reach the slices.
            VStack(spacing: 1) {
                if let reclaimable = slices.first(where: { $0.id == DonutSplit.reclaimableID }) {
                    Text(reclaimable.fraction, format: .percent.precision(.fractionLength(1)))
                        .font(DesignSystem.display(17))
                    Text("of used space")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }
            .allowsHitTesting(false)
        }
        .frame(width: diameter, height: diameter)
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Disk usage chart")
    }

    /// Slices are laid counter-clockwise from the top, in array order.
    private func startAngle(before index: Int) -> Angle {
        let preceding = slices.prefix(index).reduce(0.0) { $0 + $1.fraction }
        return .degrees(-90 + preceding * 360)
    }

    private func color(for slice: DonutSlice) -> Color {
        slice.id == DonutSplit.reclaimableID
            ? DesignSystem.accent
            : Color.primary.opacity(0.16)
    }

    private func tooltip(for slice: DonutSlice) -> String {
        let share = slice.fraction.formatted(.percent.precision(.fractionLength(1)))
        var text = "\(slice.label): \(DiskCard.bytes(slice.bytes)) — \(share) of used space"
        if slice.id == DonutSplit.reclaimableID, onSelectReclaimable != nil {
            text += ". Click to review the suggestions."
        }
        return text
    }

    private func accessibilityLabel(for slice: DonutSlice) -> String {
        let share = slice.fraction.formatted(.percent.precision(.fractionLength(1)))
        var label = "\(slice.label), \(DiskCard.bytes(slice.bytes)), \(share) of used space"
        if slice.id == DonutSplit.reclaimableID, onSelectReclaimable != nil {
            label += ". Button: scrolls to the suggestions list."
        }
        return label
    }
}
