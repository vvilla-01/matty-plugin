// libaom's way out of a mistake, which WebAssembly without exceptions doesn't have; the C library here has
// no such file for that reason. avif.c says what happens instead.
#ifndef MATTY_SETJMP_H
#define MATTY_SETJMP_H

typedef int jmp_buf[1];

int setjmp(jmp_buf from);
_Noreturn void longjmp(jmp_buf to, int value);

#endif
