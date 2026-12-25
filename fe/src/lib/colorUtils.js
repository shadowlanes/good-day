// Days scoring below this are drawn in the accent colour
export const LOW_SCORE = 5;

export const isLowScore = (score) => score < LOW_SCORE;

/**
 * Get the plain-language label for a score (0-10)
 */
export function getVibeLabel(score) {
    if (score === undefined || score === null) return "Unknown";
    if (score >= 8) return "Peak humanity";
    if (score >= 6) return "Steady and calm";
    if (score >= 4) return "Mixed bag";
    if (score >= 2) return "Rough patch";
    return "Chaos theory";
}
