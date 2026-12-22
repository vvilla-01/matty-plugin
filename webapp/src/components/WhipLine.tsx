import React from 'react';

import {COPY_WHIP, STREAM_TO, WHIP_COPIED} from '../memberLogic';

import {CheckIcon} from './icons';

const COPIED_MS = 2000;

// Two sheets of paper, one over the other: copy.
const CopyIcon: React.FC = () => (
    <svg
        width={13}
        height={13}
        viewBox='0 0 24 24'
        fill='none'
        stroke='currentColor'
        strokeWidth={2}
        strokeLinecap='round'
        strokeLinejoin='round'
        aria-hidden={true}
    >
        <rect
            x='9'
            y='9'
            width='12'
            height='12'
            rx='2'
        />
        <path d='M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1'/>
    </svg>
);

// The address streaming software publishes to (WHIP), as one quiet line:
// "Stream to", the address, and a small copy button. Nothing at all for ''
// (memberLogic.ts whipShown decides). Where the clipboard is refused, the
// address is selected instead, for the person to copy themselves.
export const WhipLine: React.FC<{address: string}> = ({address}) => {
    const [copied, setCopied] = React.useState(false);
    const target = React.useRef<HTMLSpanElement | null>(null);
    const timer = React.useRef(0);

    React.useEffect(() => () => window.clearTimeout(timer.current), []);

    if (address === '') {
        return null;
    }

    const selectIt = () => {
        const element = target.current;
        const selection = window.getSelection();
        if (element && selection) {
            selection.selectAllChildren(element);
        }
    };

    const copy = () => {
        if (!navigator.clipboard?.writeText) {
            selectIt();

            return;
        }

        navigator.clipboard.writeText(address).then(() => {
            setCopied(true);
            window.clearTimeout(timer.current);
            timer.current = window.setTimeout(() => setCopied(false), COPIED_MS);
        }, selectIt);
    };

    return (
        <p className='vntv-whip'>
            <span className='vntv-whip-label'>{STREAM_TO}</span>
            <span
                ref={target}
                className='vntv-whip-address'
            >{address}</span>
            <button
                type='button'
                className='vntv-whip-copy'
                data-copied={copied ? 'true' : undefined}
                aria-label={COPY_WHIP}
                title={COPY_WHIP}
                onClick={copy}
            >{copied ? <CheckIcon size={13}/> : <CopyIcon/>}</button>

            {/* Always there, so what is put in it is heard. */}
            <span
                className='vntv-sr-only'
                role='status'
            >{copied ? WHIP_COPIED : ''}</span>
        </p>
    );
};
