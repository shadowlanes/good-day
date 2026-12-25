// Days scoring below this are drawn in the accent colour
export const LOW_SCORE = 5;

export const isLowScore = (score) => score < LOW_SCORE;

/**
 * Get the plain-language label for a score (0-10). 5 is a normal day for the world.
 */
export function getVibeLabel(score) {
    if (score === undefined || score === null) return "Unknown";
    if (score >= 8) return "A great day";
    if (score >= 6) return "Better than usual";
    if (score >= 4) return "About normal";
    if (score >= 2) return "Worse than usual";
    return "A terrible day";
}
