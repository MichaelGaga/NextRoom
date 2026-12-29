#include <stdint.h>
void nrRun(void);
void nrLater(int id);
void nrSize(int *w, int *h);
void nrScene(const void *json, int n);
void nrPicture(int slot, int w, int h, const void *px, int x, int y, int rw, int rh);
char *nrValue(int id);
void nrAsk(const char *text, const char *yes, const char *no, int id);
uint32_t nrSeq(void);
int nrClipSecret(void);
char *nrClipFiles(void); // JSON, or NULL
char *nrClipString(int html);
void *nrClipPNG(int *n);
int nrClipWrite(const char *text, const char *html, const void *png, int n);
int nrClipWriteFiles(const char *json);
void nrPick(const char *title, int id);
void nrReveal(const char *dir);
void nrAppear(int on);
int nrFront(void);
int nrFull(int on);
void nrHold(int on);
void nrNotify(const char *title, const char *text);
void nrQuit(void);
int nrPad(int slot, uint8_t *out);
void nrPadRumble(int slot, int large, int small);
int nrSoundStart(void);
void nrSoundStop(void);
