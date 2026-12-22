// Levels (contract/README.md, "Levels"), as the panel draws them: the words
// and the one rule about who shows a level. The server decides every level;
// nothing here works one out from XP. Imports nothing, so that
// build/check-levels.mjs can run it as it is.

// The chip beside a name in a post's header.
export function levelChip(level: number): string {
    return `Lv ${level}`;
}

// What the chip says to a screen reader, and when it is pointed at.
export function levelLabel(level: number): string {
    return `Level ${level}`;
}

// The account a level is shown for, as far as Mattermost's own store knows
// it: whether it is a bot's, and its roles.
export type LevelAccount = {is_bot?: boolean; roles?: string};

function isGuest(account: LevelAccount): boolean {
    return (account.roles || '').split(/\s+/).includes('system_guest');
}

// The level to show beside somebody, or null for none. levels is GET
// /api/v1/levels's people while levels are on and the list has been read,
// and null otherwise. Everybody listed shows their level, Lv 0 included.
// While levels are on, an account that is not a bot's or a guest's and is
// not listed shows Lv 0; one Mattermost has not told this page about shows
// nothing, since it cannot be told from a bot.
export function levelShown(levels: Record<string, number> | null, userId: string | undefined, account: LevelAccount | undefined): number | null {
    if (!levels || !userId) {
        return null;
    }

    const listed = levels[userId];
    if (typeof listed === 'number' && Number.isInteger(listed) && listed >= 0) {
        return listed;
    }
    if (!account || account.is_bot || isGuest(account)) {
        return null;
    }

    return 0;
}

// A whole number of XP the way people write it: 4,675.
export function xpWords(xp: number): string {
    const whole = Math.max(0, Math.floor(Number.isFinite(xp) ? xp : 0));

    return `${String(whole).replace(/\B(?=(\d{3})+(?!\d))/g, ',')} XP`;
}

// ---- The rank card, in somebody's profile ----

export type RankCardFacts = {
    level: number;
    xp: number;
    levelXP: number;
    nextXP: number;
    rank: number;
    messages: number;
};

// The card with nothing read yet, or for somebody with no XP: what the server
// answers for them.
export function noRankCard(level: number): RankCardFacts {
    return {level, xp: 0, levelXP: 0, nextXP: 100, rank: 0, messages: 0};
}

export function rankCardTitle(facts: RankCardFacts): string {
    return levelLabel(facts.level);
}

// "Rank 2 · 1,240 XP", or "No XP yet" for somebody with none.
export function rankCardMeta(facts: RankCardFacts): string {
    if (facts.rank <= 0 || facts.xp <= 0) {
        return 'No XP yet';
    }

    return `Rank ${facts.rank} · ${xpWords(facts.xp)}`;
}

// The words under the bar: "125 of 295 XP to level 4".
export function rankCardBar(facts: RankCardFacts): string {
    return `${xpWords(facts.levelXP).replace(/ XP$/, '')} of ${xpWords(facts.nextXP)} to level ${facts.level + 1}`;
}

// How far into the level the bar is, from 0 to 1.
export function rankCardFill(facts: RankCardFacts): number {
    if (!(facts.nextXP > 0) || !(facts.levelXP > 0)) {
        return 0;
    }

    return Math.min(1, facts.levelXP / facts.nextXP);
}

// "12 messages earned XP", for the card's tooltip.
export function rankCardMessages(facts: RankCardFacts): string {
    return facts.messages === 1 ? '1 message earned XP' : `${Math.max(0, facts.messages)} messages earned XP`;
}

// ---- The Chat board ----

export const CHAT_TAB = 'Chat';
export const CHAT_HEADING = 'Most XP';
export const CHAT_NONE = 'Nobody has XP yet. Messages in channels earn it.';

// The line under the board's heading: "Top 10 of 25" while the board shows
// fewer than the total, and "4 people · 9,120 XP between them" when everybody
// is on it.
export function chatBoardSub(total: number, leaders: {xp: number}[]): string {
    if (leaders.length > 0 && total > leaders.length) {
        return `Top ${leaders.length} of ${total}`;
    }

    const xp = leaders.reduce((sum, leader) => sum + Math.max(0, leader.xp), 0);
    const people = total === 1 ? '1 person' : `${total} people`;

    return `${people} · ${xpWords(xp)} between them`;
}
