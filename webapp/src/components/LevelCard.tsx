import React from 'react';

import {fetchLevelPerson} from '../client';
import {
    levelChip,
    noRankCard,
    rankCardBar,
    rankCardFill,
    rankCardMessages,
    rankCardMeta,
    rankCardTitle,
    type RankCardFacts,
} from '../levelsLogic';

type Props = {
    userId: string;

    // Their level as GET /api/v1/levels has it, drawn until the card's own
    // read lands, and the cue to read again when it changes.
    level: number;
};

// Somebody's rank card, in their profile popover, while levels are on: their
// level, their place by XP and a bar to the next level, as GET
// /api/v1/levels/person says (contract/README.md, "Levels"). Read as the
// popover opens, and again if their level changes while it is open. Until
// the answer lands, or if it never does, the card shows the level from the
// list and no XP.
export const LevelCard: React.FC<Props> = ({userId, level}) => {
    const [facts, setFacts] = React.useState<RankCardFacts | null>(null);

    React.useEffect(() => {
        let current = true;
        fetchLevelPerson(userId).then((answer) => {
            if (current) {
                setFacts(answer);
            }
        }).catch(() => {
            // The list's level stands.
        });

        return () => {
            current = false;
        };
    }, [userId, level]);

    const shown = facts && facts.level === level ? facts : (facts ? {...facts, level} : noRankCard(level));
    const fill = rankCardFill(shown);

    return (
        <div
            className='vntv-factrow vntv-factrow-level'
            title={facts ? rankCardMessages(facts) : undefined}
        >
            <span
                className='vntv-factrow-mark'
                aria-hidden={true}
            ><span className='vntv-level-chip vntv-level-chip-big'>{levelChip(shown.level)}</span></span>
            <span className='vntv-factrow-text'>
                <span className='vntv-factrow-title'>{rankCardTitle(shown)}</span>
                <span className='vntv-factrow-meta'>{rankCardMeta(shown)}</span>
                <span
                    className='vntv-level-bar'
                    role='progressbar'
                    aria-label={rankCardBar(shown)}
                    aria-valuemin={0}
                    aria-valuemax={shown.nextXP}
                    aria-valuenow={shown.levelXP}
                >
                    <span
                        className='vntv-level-fill'
                        style={{width: `${Math.round(fill * 100)}%`}}
                    />
                </span>
                <span className='vntv-level-words'>{rankCardBar(shown)}</span>
            </span>
        </div>
    );
};
