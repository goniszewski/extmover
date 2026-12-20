import SwiftUI

/// ExtMover design system — single source of truth for colors, spacing,
/// corner radii, and typography. All views should reference these tokens
/// instead of hardcoding values, so the visual identity stays consistent
/// and can be adjusted in one place.
///
/// Brand color: teal (`extAccent`) — technical, calm, distinct from
/// Offload's orange. Semantic colors (success/warning/danger) are reserved
/// for status communication only.
enum DesignSystem {

    // MARK: - Brand Colors

    /// Primary brand accent — teal. Used for interactive elements,
    /// active states, progress bars, and brand moments.
    static let accent = Color(red: 0.10, green: 0.65, blue: 0.65)
    /// Lighter teal for hover/pressed states and subtle backgrounds.
    static let accentLight = Color(red: 0.10, green: 0.65, blue: 0.65).opacity(0.12)
    /// Even lighter teal for borders and dividers.
    static let accentBorder = Color(red: 0.10, green: 0.65, blue: 0.65).opacity(0.25)
    /// Deep teal for gradient endpoints.
    static let accentDeep = Color(red: 0.06, green: 0.45, blue: 0.50)

    // MARK: - Semantic Colors

    /// Success / healthy state.
    static let success = Color(red: 0.20, green: 0.78, blue: 0.35)
    static let successLight = Color(red: 0.20, green: 0.78, blue: 0.35).opacity(0.12)

    /// Warning / needs attention.
    static let warning = Color(red: 0.95, green: 0.60, blue: 0.15)
    static let warningLight = Color(red: 0.95, green: 0.60, blue: 0.15).opacity(0.10)
    static let warningBorder = Color(red: 0.95, green: 0.60, blue: 0.15).opacity(0.30)

    /// Danger / error / broken.
    static let danger = Color(red: 0.90, green: 0.25, blue: 0.25)
    static let dangerLight = Color(red: 0.90, green: 0.25, blue: 0.25).opacity(0.08)
    static let dangerBorder = Color(red: 0.90, green: 0.25, blue: 0.25).opacity(0.25)

    /// Sleeping / offline / neutral.
    static let sleeping = Color.secondary

    // MARK: - Surface Colors

    /// Card background — subtle elevated surface.
    static let cardBackground = Color.primary.opacity(0.04)
    /// Card background with slight elevation for important cards.
    static let cardBackgroundElevated = Color.primary.opacity(0.06)
    /// Subtle border for cards.
    static let cardBorder = Color.primary.opacity(0.08)
    /// Divider color.
    static let divider = Color.primary.opacity(0.08)

    // MARK: - Spacing Scale (4pt base)

    static let space1: CGFloat = 4
    static let space2: CGFloat = 8
    static let space3: CGFloat = 12
    static let space4: CGFloat = 16
    static let space5: CGFloat = 20
    static let space6: CGFloat = 24
    static let space8: CGFloat = 32

    // MARK: - Corner Radius Scale

    static let radiusSmall: CGFloat = 6
    static let radiusMedium: CGFloat = 10
    static let radiusLarge: CGFloat = 14
    static let radiusXL: CGFloat = 20

    // MARK: - Typography

    /// Monospaced font for numbers, paths, sizes.
    static func mono(_ size: CGFloat, weight: Font.Weight = .regular) -> Font {
        .system(size: size, weight: weight, design: .monospaced)
    }

    /// Rounded font for big display numbers.
    static func display(_ size: CGFloat, weight: Font.Weight = .bold) -> Font {
        .system(size: size, weight: weight, design: .rounded)
    }

    // MARK: - Status Color Mapping

    /// Maps an entry status to its semantic color.
    static func statusColor(for status: EntryStatus) -> Color {
        switch status {
        case .ok: return success
        case .offline: return sleeping
        case .brokenSymlink: return warning
        case .brokenExternal, .brokenBoth: return danger
        }
    }

    /// Maps an entry status to its light background color.
    static func statusBackground(for status: EntryStatus) -> Color {
        switch status {
        case .ok: return successLight
        case .offline: return Color.secondary.opacity(0.08)
        case .brokenSymlink: return warningLight
        case .brokenExternal, .brokenBoth: return dangerLight
        }
    }

    // MARK: - Gradients

    /// Brand gradient for hero elements and the app icon.
    static let brandGradient = LinearGradient(
        colors: [accent, accentDeep],
        startPoint: .topLeading,
        endPoint: .bottomTrailing
    )

    /// Subtle background gradient for the manager window header.
    static let headerGradient = LinearGradient(
        colors: [accentLight, Color.clear],
        startPoint: .top,
        endPoint: .bottom
    )
}

// MARK: - View Extensions

extension View {
    /// Applies the standard card style: background, border, corner radius.
    func extCard(elevated: Bool = false, cornerRadius: CGFloat = DesignSystem.radiusMedium) -> some View {
        self
            .background(
                elevated ? DesignSystem.cardBackgroundElevated : DesignSystem.cardBackground,
                in: RoundedRectangle(cornerRadius: cornerRadius)
            )
            .overlay {
                RoundedRectangle(cornerRadius: cornerRadius)
                    .stroke(DesignSystem.cardBorder, lineWidth: 1)
            }
    }

    /// Applies a colored card style with tinted background and border.
    func extTintedCard(color: Color, cornerRadius: CGFloat = DesignSystem.radiusMedium) -> some View {
        self
            .background(color.opacity(0.08), in: RoundedRectangle(cornerRadius: cornerRadius))
            .overlay {
                RoundedRectangle(cornerRadius: cornerRadius)
                    .stroke(color.opacity(0.25), lineWidth: 1)
            }
    }
}
