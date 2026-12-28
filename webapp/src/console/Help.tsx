import React from 'react';

import {piecesOf} from './layout';

// Help from plugin.json, in the page's own type.

export const HelpLine: React.FC<{text: string}> = ({text}) => (
    <>
        {piecesOf(text).map((piece, index) => {
            const key = `${index}-${piece.kind}`;
            switch (piece.kind) {
            case 'strong':
                return <strong key={key}>{piece.text}</strong>;
            case 'code':
                return (
                    <code
                        key={key}
                        className='vntv-console-code'
                    >{piece.text}</code>
                );
            case 'link':
                return (
                    <a
                        key={key}
                        href={piece.href}
                        target='_blank'
                        rel='noopener noreferrer'
                    >{piece.text}</a>
                );
            default:
                return <React.Fragment key={key}>{piece.text}</React.Fragment>;
            }
        })}
    </>
);

type Props = {
    id: string;
    lead: string;
    rest: string[];

    // The setting's name, said after More for a screen reader.
    name: string;
};

// The first line, always there, and the rest behind More.
export const Help: React.FC<Props> = ({id, lead, rest, name}) => {
    const [open, setOpen] = React.useState(false);
    if (lead === '') {
        return null;
    }

    return (
        <div className='vntv-console-help'>
            <p id={id}>
                <HelpLine text={lead}/>
            </p>
            {rest.length > 0 ? (
                <>
                    {' '}
                    <button
                        type='button'
                        className='vntv-console-link'
                        aria-expanded={open}
                        aria-controls={`${id}-more`}
                        aria-label={`${open ? 'Less' : 'More'} about ${name}`}
                        onClick={() => setOpen(!open)}
                    >{open ? 'Less' : 'More'}</button>
                    <div
                        id={`${id}-more`}
                        className='vntv-console-more'
                        hidden={!open}
                    >
                        {open ? rest.map((line) => (
                            <p key={line}>
                                <HelpLine text={line}/>
                            </p>
                        )) : null}
                    </div>
                </>
            ) : null}
        </div>
    );
};
