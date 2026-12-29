#include <stdint.h>
int nrhMay(void);         // 1: may copy the screen, 2: may use the mouse and keyboard
void nrhAskMay(int what); // macOS asks, or its page for it opens
void nrhShotUse(int on);  // count of who is copying the screen
unsigned nrhShotWait(unsigned seen, int ms);
int nrhShotCopy(void *to, int room, int *w, int *h, unsigned *no); // bytes, or 0 if there's no picture yet
char *nrhShotTrouble(void);
int nrhLocked(void);
int nrhPointer(int *x, int *y);
void nrhMove(int x, int y);
void nrhButton(int b, int down);
void nrhWheel(int n);
void nrhKey(int code, int down);
void nrhCaps(void);
void nrhDark(int on);
void nrhAwake(int full);
void nrhPill(const char *who); // NULL takes it away
void nrhAllow(const char *text); // the same
int nrhPower(int again);
