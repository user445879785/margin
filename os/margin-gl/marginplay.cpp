/*
 * marginplay: a film played the way Android plays it (2026-12-03, user: "when it had Android I
 * watched 1080p 60 fps; use the same way Android does").
 *
 * Android didn't decode films on the processor: its media player (libmedia's MediaPlayer,
 * served by mediaserver: stagefright, the chip's own video decoder through OMX, AudioFlinger
 * for the sound) decoded on the video hardware and posted the frames to a SurfaceFlinger layer,
 * which the display hardware scales. This helper asks for exactly that, and stays running so
 * Margin can drive it (2026-12-04, Playbox plays films this way):
 *
 *   marginplay <file | HTTP://address>
 *
 * Two layers over Margin's own (0x40000001): the film (0x40000002) and, above it, Margin's
 * controls, timeline and subtitles (0x40000003, RGBA, drawn by the processor only when they
 * change, cropped to what shows, hidden when nothing does). Both start hidden.
 *
 * An address is given in capitals ("HTTP://127.0.0.1:..."): mediaserver checks the INTERNET
 * permission for "http://" (case-sensitive), through system_server's permission service, which
 * isn't running (the check would wait forever); stagefright itself reads the scheme in any case.
 *
 * stdin, one command a line:
 *   start | pause | seek <ms> | vol <0-1000> | show | hide | quit
 *   rect <x> <y> <w> <h> <flip>   the film's layer, in the panel's landscape pixels
 *   ui <x> <y> <w> <h>            then w*h*4 bytes, RGBA premultiplied: part of the controls layer
 *   uicrop <x> <y> <w> <h>        the part of the controls layer that shows (w 0: none)
 * stdout, one event a line:
 *   ready | prepared <w> <h> <duration ms> <ms taken> | pos <ms> <playing 0/1> | error <what>
 *   lines starting with "# " are notes for the log.
 * End of stdin (Margin gone) or quit: the player stops and the layers go with the process.
 *
 * Needs SurfaceFlinger and mediaserver running (margin-init starts mediaserver). Built like
 * marginsf (build.sh).
 */
typedef unsigned int u32;

extern "C" {
int snprintf(char *, unsigned, const char *, ...);
long write(int, const void *, unsigned);
long read(int, void *, unsigned);
int pipe(int *);
int open(const char *, int, ...);
long long lseek64(int, long long, int);
void *calloc(unsigned, unsigned);
void *memcpy(void *, const void *, unsigned);
void *dlopen(const char *, int);
void *dlsym(void *, const char *);
const char *dlerror(void);
void exit(int);
int usleep(unsigned);
int clock_gettime(int, void *);
struct pollfd { int fd; short events, revents; };
int poll(struct pollfd *, unsigned long, int);
int pthread_create(unsigned long *, const void *, void *(*)(void *), void *);
}

/* Each line is made in a buffer of its own and written at once: the volume thread prints too. */
#define say(...) do { char out_[512]; int n_ = snprintf(out_, sizeof out_, __VA_ARGS__); write(1, out_, n_); } while (0)
#define fail(...) do { say("error " __VA_ARGS__); exit(1); } while (0)

struct sp {
	void *p;
	sp() : p(0) {}
	~sp() {}
};

static void *lib(const char *name) {
	void *h = dlopen(name, 0);
	if (!h) fail("dlopen %s: %s\n", name, dlerror());
	return h;
}
static void *need(void *h, const char *sym) {
	void *p = dlsym(h, sym);
	if (!p) fail("no %s\n", sym);
	return p;
}
/* The first of several names (they changed between Android versions) that the library has. */
static void *either(void *h, const char *a, const char *b, const char *c) {
	void *p = dlsym(h, a);
	if (!p && b) p = dlsym(h, b);
	if (!p && c) p = dlsym(h, c);
	if (!p) fail("none of %s / %s / %s\n", a, b ? b : "-", c ? c : "-");
	return p;
}
static long ms() {
	struct { long s, ns; } t;
	clock_gettime(1 /* CLOCK_MONOTONIC */, &t);
	return t.s * 1000 + t.ns / 1000000;
}

/* RefBase's layout (Android 4.2): a vtable pointer, then mRefs, a weakref_impl laid out as
 * mStrong, mWeak, mBase (the RefBase it belongs to), mFlags. MediaPlayer reaches RefBase
 * through virtual inheritance, so where its RefBase part sits isn't known here: it's the word
 * pair whose mRefs points back at it (found at +116 on the tablet, strong 1<<28, weak 1).
 * Words in the object that aren't pointers can look like one (2026-12-03: the float 1.0f,
 * 0x3f800000, a default volume, was followed into unmapped memory: SIGSEGV). So a candidate is
 * copied through a pipe first: the kernel answers EFAULT for memory that isn't there. */
static int peek(u32 addr, u32 *w, unsigned n) {
	static int fd[2] = {-1, -1};
	static volatile int busy; /* both threads peek: one pipe, one at a time */
	while (__sync_lock_test_and_set(&busy, 1)) usleep(100);
	int ok = 0;
	if (fd[0] >= 0 || pipe(fd) == 0) {
		long r = write(fd[1], (const void *)addr, n * 4);
		if (r > 0) ok = read(fd[0], w, r) == r && r == (long)(n * 4); /* a part (the rest unmapped): drained */
	}
	__sync_lock_release(&busy);
	return ok;
}
static void *refBaseOf(void *obj, unsigned size) {
	for (unsigned o = 0; o + 8 <= size; o += 4) {
		u32 refs = *(u32 *)((char *)obj + o + 4);
		if (refs < 0x10000 || (refs & 3)) continue;
		u32 w[4];
		if (!peek(refs, w, 4)) continue;
		if (w[2] == (u32)((char *)obj + o)) {
			say("# RefBase at +%u: strong %08x weak %08x\n", o, w[0], w[1]);
			return (char *)obj + o;
		}
	}
	return 0;
}

/* --- the music stream's volume --------------------------------------------------------------
 * Android's AudioService (Java, not running here) sets every stream's volume at start; without
 * it AudioPolicyManager's index stays 0 and the music stream is silent (2026-12-04, order 0002:
 * dumpsys media.audio_flinger showed stream 3 at -Inf). Setting it needs MODIFY_AUDIO_SETTINGS,
 * which mediaserver asks system_server's "permission" service about, and that isn't running:
 * the call waited forever ("Waiting to check permission ... from uid=0"). So this helper first
 * registers a "permission" service of its own that says yes (a BBinder whose onTransact answers
 * IPermissionController's checkPermission), then sets the volume. All on its own thread, with
 * its own text buffer: if anything here stalls, the film still plays (silently). */
static void *soundLibs[3]; /* libbinder, libmedia, libutils */
static int (*origOnTransact)(void *, u32, const void *, void *, u32);
static int (*writeInt32)(void *, int);
static volatile int permAnswered;

static int permOnTransact(void *self, u32 code, const void *data, void *reply, u32 flags) {
	if (code == 1 /* CHECK_PERMISSION_TRANSACTION */) {
		writeInt32(reply, 0); /* no exception */
		writeInt32(reply, 1); /* granted */
		permAnswered++;
		return 0;
	}
	return origOnTransact(self, code, data, reply, flags);
}

static void note(const char *fmt, int a, int b, int c, int d) {
	char buf[200];
	int n = snprintf(buf, sizeof buf, fmt, a, b, c, d);
	write(1, buf, n);
}

/* permissionService registers the yes-saying "permission" service; 0 on success. */
static int permissionService() {
	void *binder = soundLibs[0], *utils = soundLibs[2];
	typedef void (*ctor_t)(void *);
	typedef void (*s16_t)(void *, const char *);
	typedef int (*wptr_t)(void *, const void *);
	typedef sp (*self_t)();
	typedef sp (*ctxobj_t)(void *, const sp *);
	typedef int (*transact_t)(void *, u32, const void *, void *, u32);
	typedef void (*ref_t)(const void *, const void *);
	ctor_t bbinderNew = (ctor_t)dlsym(binder, "_ZN7android7BBinderC1Ev");
	void *onT = dlsym(binder, "_ZN7android7BBinder10onTransactEjRKNS_6ParcelEPS1_j");
	ctor_t parcelNew = (ctor_t)dlsym(binder, "_ZN7android6ParcelC1Ev");
	wptr_t token = (wptr_t)dlsym(binder, "_ZN7android6Parcel19writeInterfaceTokenERKNS_8String16E");
	wptr_t str16 = (wptr_t)dlsym(binder, "_ZN7android6Parcel13writeString16ERKNS_8String16E");
	wptr_t strong = (wptr_t)dlsym(binder, "_ZN7android6Parcel17writeStrongBinderERKNS_2spINS_7IBinderEEE");
	writeInt32 = (int (*)(void *, int))dlsym(binder, "_ZN7android6Parcel10writeInt32Ei");
	self_t procSelf = (self_t)dlsym(binder, "_ZN7android12ProcessState4selfEv");
	ctxobj_t ctxObj = (ctxobj_t)dlsym(binder, "_ZN7android12ProcessState16getContextObjectERKNS_2spINS_7IBinderEEE");
	transact_t bpTransact = (transact_t)dlsym(binder, "_ZN7android8BpBinder8transactEjRKNS_6ParcelEPS1_j");
	s16_t String16 = (s16_t)dlsym(utils, "_ZN7android8String16C1EPKc");
	ref_t incStrong = (ref_t)dlsym(utils, "_ZNK7android7RefBase9incStrongEPKv");
	if (!bbinderNew || !onT || !parcelNew || !token || !str16 || !strong || !writeInt32 || !procSelf ||
		!ctxObj || !bpTransact || !String16 || !incStrong) {
		note("# permission service: a function is missing\n", 0, 0, 0, 0);
		return -1;
	}
	/* A plain BBinder, then its table of virtual functions copied with onTransact replaced. The
	 * words before the table's start (offsets, type info) come along; RefBase's own table (a
	 * virtual base) is left as it is. */
	void *obj = calloc(1, 256);
	bbinderNew(obj);
	static u32 table[120];
	u32 vt = *(u32 *)obj;
	if (!peek(vt - 8 * 4, table, 120)) {
		note("# permission service: can't read BBinder's table\n", 0, 0, 0, 0);
		return -1;
	}
	int k = -1;
	for (int i = 8; i < 120; i++)
		if (table[i] == (u32)onT) { k = i; break; }
	if (k < 0) {
		note("# permission service: onTransact not in BBinder's table\n", 0, 0, 0, 0);
		return -1;
	}
	origOnTransact = (int (*)(void *, u32, const void *, void *, u32))onT;
	table[k] = (u32)permOnTransact;
	*(u32 *)obj = (u32)&table[8];
	void *rb = refBaseOf(obj, 256);
	if (!rb) {
		note("# permission service: no RefBase in the BBinder\n", 0, 0, 0, 0);
		return -1;
	}
	incStrong(rb, obj); /* ours, for good */
	/* servicemanager (handle 0): ADD_SERVICE_TRANSACTION (3) "permission". */
	sp proc = procSelf();
	sp none;
	sp sm = ctxObj(proc.p, &none);
	if (!sm.p) {
		note("# permission service: no service manager\n", 0, 0, 0, 0);
		return -1;
	}
	void *data = calloc(1, 512), *reply = calloc(1, 512);
	parcelNew(data);
	parcelNew(reply);
	char ifname[16], name[16];
	String16(ifname, "android.os.IServiceManager");
	String16(name, "permission");
	sp me;
	me.p = obj;
	token(data, ifname);
	str16(data, name);
	strong(data, &me);
	writeInt32(data, 0); /* not for isolated processes */
	int err = bpTransact(sm.p, 3, data, reply, 0);
	note("# permission service registered (%d, onTransact slot %d)\n", err, k - 8, 0, 0);
	return err;
}

static void *soundSetup(void *) {
	void *media = soundLibs[1];
	typedef int (*initvol_t)(int, int, int);
	typedef int (*setidx_t)(int, int, u32);
	typedef int (*getidx_t)(int, int *, u32);
	initvol_t initVol = (initvol_t)dlsym(media, "_ZN7android11AudioSystem16initStreamVolumeE19audio_stream_type_tii");
	setidx_t setIdx = (setidx_t)dlsym(media, "_ZN7android11AudioSystem20setStreamVolumeIndexE19audio_stream_type_tij");
	getidx_t getIdx = (getidx_t)dlsym(media, "_ZN7android11AudioSystem20getStreamVolumeIndexE19audio_stream_type_tPij");
	if (!initVol || !setIdx) {
		note("# no AudioSystem volume calls\n", 0, 0, 0, 0);
		return 0;
	}
	if (permissionService() != 0) {
		note("# music volume not set (it would wait forever without the permission service)\n", 0, 0, 0, 0);
		return 0;
	}
	long t0 = ms();
	int before = -1;
	if (getIdx) getIdx(3, &before, 0x2);
	int e1 = initVol(3 /* MUSIC */, 0, 15);
	const u32 devs[] = {0x40000000 /* default */, 0x2 /* speaker */, 0x4 /* headset */, 0x8 /* headphone */};
	int e2 = 0;
	for (unsigned i = 0; i < 4; i++) e2 |= setIdx(3, 15, devs[i]);
	int after = -1;
	if (getIdx) getIdx(3, &after, 0x2);
	note("# music volume index %d -> %d (init %d, set %d)\n", before, after, e1, e2);
	note("# volume set in %d ms, %d permission checks answered\n", (int)(ms() - t0), permAnswered, 0, 0);
	return 0;
}

/* stdin, read a line at a time (commands are short; the controls' pixels follow a "ui" line). */
static int readFull(void *p, unsigned n) {
	char *c = (char *)p;
	while (n > 0) {
		long r = read(0, c, n);
		if (r <= 0) return 0;
		c += r, n -= r;
	}
	return 1;
}
static int readLine(char *line, unsigned size) {
	unsigned n = 0;
	for (;;) {
		char ch;
		if (read(0, &ch, 1) != 1) return 0;
		if (ch == '\n') break;
		if (n + 1 < size) line[n++] = ch;
	}
	line[n] = 0;
	return 1;
}
/* The numbers after the command word. */
static int args(const char *s, int *v, int max) {
	int n = 0;
	while (*s && *s != ' ') s++;
	while (*s && n < max) {
		while (*s == ' ') s++;
		if (!*s) break;
		int neg = *s == '-', x = 0;
		if (neg) s++;
		while (*s >= '0' && *s <= '9') x = x * 10 + (*s++ - '0');
		v[n++] = neg ? -x : x;
		while (*s && *s != ' ') s++;
	}
	return n;
}
static int is(const char *line, const char *word) {
	while (*word && *line == *word) line++, word++;
	return !*word && (*line == 0 || *line == ' ');
}

/* ANativeWindow (Android 4.2 system/window.h), for drawing the controls layer with the
 * processor: perform(NATIVE_WINDOW_LOCK = 11 / UNLOCK_AND_POST = 12), as ANativeWindow_lock. */
struct ANativeWindow {
	u32 magic, version, reserved[4];
	void *incRef, *decRef;
	u32 flags;
	int minSwap, maxSwap;
	float xdpi, ydpi;
	long oem[4];
	void *setSwapInterval, *dequeueOld, *lockOld, *queueOld, *query;
	int (*perform)(ANativeWindow *, int, ...);
};
struct WindowBuffer { int width, height, stride, format; void *bits; u32 reserved[6]; };
struct ARect { int left, top, right, bottom; };
struct Rect { int left, top, right, bottom; };

static ANativeWindow *windowOf(void *surface) {
	for (int off = 0; off <= 64; off += 4)
		if (*(u32 *)((char *)surface + off) == 0x5f776e64 /* '_wnd' */)
			return (ANativeWindow *)((char *)surface + off);
	return 0;
}


/* The controls through the GPU, when the processor can't lock the layer (bridge orders
 * 0003-0004: every step answered 0 but the lock said -22). As marginsf does it: an EGL window
 * on the layer, the controls as one 1920x1200 texture (rows sent as they change), a quad
 * drawn over the whole layer and swapped. The texture is premultiplied RGBA, as
 * SurfaceFlinger blends a layer with alpha. */
typedef void *EGLDisplay, *EGLConfig, *EGLSurface, *EGLContext;
static struct {
	EGLDisplay dpy;
	EGLSurface surf;
	int (*swap)(EGLDisplay, EGLSurface);
	void (*texSub)(u32, int, int, int, int, int, u32, u32, const void *);
	void (*draw)(u32, int, int);
	u32 (*error)();
} gq;
static int glUI(ANativeWindow *win, int W, int H) {
	void *egl = dlopen("libEGL.so", 0), *gl = dlopen("libGLESv2.so", 0);
	if (!egl || !gl) { say("# controls on the GPU: no EGL/GLES library\n"); return -1; }
#define GLF(lib, name, ...) __typeof__(__VA_ARGS__) name = (__typeof__(__VA_ARGS__))dlsym(lib, #name); if (!name) { say("# controls on the GPU: no " #name "\n"); return -1; }
	GLF(egl, eglGetDisplay, EGLDisplay (*)(void *))
	GLF(egl, eglInitialize, int (*)(EGLDisplay, int *, int *))
	GLF(egl, eglChooseConfig, int (*)(EGLDisplay, const int *, EGLConfig *, int, int *))
	GLF(egl, eglCreateWindowSurface, EGLSurface (*)(EGLDisplay, EGLConfig, void *, const int *))
	GLF(egl, eglCreateContext, EGLContext (*)(EGLDisplay, EGLConfig, EGLContext, const int *))
	GLF(egl, eglMakeCurrent, int (*)(EGLDisplay, EGLSurface, EGLSurface, EGLContext))
	GLF(egl, eglSwapBuffers, int (*)(EGLDisplay, EGLSurface))
	GLF(egl, eglGetError, int (*)())
	GLF(gl, glViewport, void (*)(int, int, int, int))
	GLF(gl, glCreateShader, u32 (*)(u32))
	GLF(gl, glShaderSource, void (*)(u32, int, const char **, const int *))
	GLF(gl, glCompileShader, void (*)(u32))
	GLF(gl, glGetShaderiv, void (*)(u32, u32, int *))
	GLF(gl, glCreateProgram, u32 (*)())
	GLF(gl, glAttachShader, void (*)(u32, u32))
	GLF(gl, glBindAttribLocation, void (*)(u32, u32, const char *))
	GLF(gl, glLinkProgram, void (*)(u32))
	GLF(gl, glUseProgram, void (*)(u32))
	GLF(gl, glGetUniformLocation, int (*)(u32, const char *))
	GLF(gl, glUniform1i, void (*)(int, int))
	GLF(gl, glEnableVertexAttribArray, void (*)(u32))
	GLF(gl, glVertexAttribPointer, void (*)(u32, int, u32, unsigned char, int, const void *))
	GLF(gl, glGenTextures, void (*)(int, u32 *))
	GLF(gl, glBindTexture, void (*)(u32, u32))
	GLF(gl, glTexParameteri, void (*)(u32, u32, int))
	GLF(gl, glTexImage2D, void (*)(u32, int, int, int, int, int, u32, u32, const void *))
	GLF(gl, glTexSubImage2D, void (*)(u32, int, int, int, int, int, u32, u32, const void *))
	GLF(gl, glDrawArrays, void (*)(u32, int, int))
	GLF(gl, glDisable, void (*)(u32))
	GLF(gl, glGetError, u32 (*)())
#undef GLF
	EGLDisplay dpy = eglGetDisplay(0);
	if (!eglInitialize(dpy, 0, 0)) { say("# controls on the GPU: eglInitialize 0x%x\n", eglGetError()); return -1; }
	const int cfgAttr[] = {0x3033, 4, 0x3040, 4, 0x3024, 8, 0x3023, 8, 0x3022, 8, 0x3021, 8, 0x3038};
	EGLConfig cfg;
	int n = 0;
	if (!eglChooseConfig(dpy, cfgAttr, &cfg, 1, &n) || n < 1) { say("# controls on the GPU: eglChooseConfig 0x%x\n", eglGetError()); return -1; }
	EGLSurface surf = eglCreateWindowSurface(dpy, cfg, win, 0);
	if (!surf) { say("# controls on the GPU: eglCreateWindowSurface 0x%x\n", eglGetError()); return -1; }
	const int ctxAttr[] = {0x3098, 2, 0x3038};
	EGLContext ctx = eglCreateContext(dpy, cfg, 0, ctxAttr);
	if (!ctx || !eglMakeCurrent(dpy, surf, surf, ctx)) { say("# controls on the GPU: context 0x%x\n", eglGetError()); return -1; }
	glViewport(0, 0, W, H);
	const char *src[2] = {
		"attribute vec2 p; attribute vec2 t; varying highp vec2 uv;"
		"void main(){ uv = t; gl_Position = vec4(p, 0.0, 1.0); }",
		"precision highp float; uniform sampler2D img; varying highp vec2 uv;"
		"void main(){ gl_FragColor = texture2D(img, uv); }"};
	u32 prog = glCreateProgram();
	for (int i = 0; i < 2; i++) {
		u32 sh = glCreateShader(i == 0 ? 0x8B31 : 0x8B30);
		glShaderSource(sh, 1, &src[i], 0);
		glCompileShader(sh);
		int ok = 0;
		glGetShaderiv(sh, 0x8B81, &ok);
		if (!ok) { say("# controls on the GPU: shader %d doesn't compile\n", i); return -1; }
		glAttachShader(prog, sh);
	}
	glBindAttribLocation(prog, 0, "p");
	glBindAttribLocation(prog, 1, "t");
	glLinkProgram(prog);
	glUseProgram(prog);
	glUniform1i(glGetUniformLocation(prog, "img"), 0);
	/* The layer's top row is the texture's first: GL's y goes up. */
	static const float quad[16] = {-1, 1, 0, 0, -1, -1, 0, 1, 1, 1, 1, 0, 1, -1, 1, 1};
	glEnableVertexAttribArray(0);
	glEnableVertexAttribArray(1);
	glVertexAttribPointer(0, 2, 0x1406 /* FLOAT */, 0, 16, &quad[0]);
	glVertexAttribPointer(1, 2, 0x1406, 0, 16, &quad[2]);
	u32 tex;
	glGenTextures(1, &tex);
	glBindTexture(0x0DE1, tex);
	glTexParameteri(0x0DE1, 0x2801 /* MIN_FILTER */, 0x2600 /* NEAREST */);
	glTexParameteri(0x0DE1, 0x2800 /* MAG_FILTER */, 0x2600);
	glTexParameteri(0x0DE1, 0x2802 /* WRAP_S */, 0x812F /* CLAMP_TO_EDGE */);
	glTexParameteri(0x0DE1, 0x2803 /* WRAP_T */, 0x812F);
	glTexImage2D(0x0DE1, 0, 0x1908 /* RGBA */, W, H, 0, 0x1908, 0x1401 /* UNSIGNED_BYTE */, 0);
	glDisable(0x0BE2 /* BLEND: the quad replaces the layer's pixels */);
	u32 e = glGetError();
	if (e) { say("# controls on the GPU: GL error 0x%x\n", e); return -1; }
	gq.dpy = dpy, gq.surf = surf, gq.swap = eglSwapBuffers;
	gq.texSub = glTexSubImage2D, gq.draw = glDrawArrays, gq.error = glGetError;
	return 0;
}
/* Rows y..y+h of the mirror (whole width) to the texture. */
static void glUIUpload(const unsigned char *mirror, int W, int y, int h) {
	gq.texSub(0x0DE1, 0, 0, y, W, h, 0x1908, 0x1401, mirror + y * W * 4);
}
/* The whole layer drawn from the texture and shown: once per batch of "ui" commands (a swap
 * waits for the panel, ~16 ms: one per rectangle made the controls lag behind a finger). */
static void glUIShow() {
	gq.draw(5 /* TRIANGLE_STRIP */, 0, 4);
	gq.swap(gq.dpy, gq.surf);
}

/* The player's commands run on a thread of their own (playerLoop): Android's player can keep a
 * call (pause, seekTo) waiting for as long as the film's data takes to come, and the controls,
 * read and drawn by the main thread, must not wait with it (2026-12-04: after a drag through a
 * torrent film nothing answered for 10 s). The main thread only says what it wants; a newer
 * wish replaces one not yet done. */
static struct {
	void *mp;
	int (*start)(void *), (*pause)(void *), (*stop)(void *), (*isPlaying)(void *);
	int (*seekTo)(void *, int), (*getPos)(void *, int *);
	int (*setVolume)(void *, float, float);
	volatile int wantSeek, wantPlay, wantVol; /* -1: nothing asked */
	volatile int quit, stopped;
} pl = {0, 0, 0, 0, 0, 0, 0, 0, -1, -1, -1, 0, 0};

static void *playerLoop(void *) {
	int started = 0, err;
	long nextPos = 0;
	for (;;) {
		if (pl.quit) {
			pl.stop(pl.mp);
			pl.stopped = 1;
			return 0;
		}
		int s = __sync_lock_test_and_set(&pl.wantSeek, -1);
		if (s >= 0) {
			if ((err = pl.seekTo(pl.mp, s))) say("# seek: %d\n", err);
			nextPos = 0;
		}
		int p = __sync_lock_test_and_set(&pl.wantPlay, -1);
		if (p == 1) {
			if ((err = pl.start(pl.mp))) say("# start: %d\n", err);
			started = 1, nextPos = 0;
		} else if (p == 0) {
			if ((err = pl.pause(pl.mp))) say("# pause: %d\n", err);
			nextPos = 0;
		}
		int v = __sync_lock_test_and_set(&pl.wantVol, -1);
		if (v >= 0) pl.setVolume(pl.mp, v / 1000.0f, v / 1000.0f);
		long now = ms();
		if (started && now >= nextPos) {
			int pos = 0;
			pl.getPos(pl.mp, &pos);
			say("pos %d %d\n", pos, pl.isPlaying(pl.mp) ? 1 : 0);
			nextPos = now + 250;
		}
		usleep(15000);
	}
}

int main(int argc, char **argv) {
	if (argc < 2) fail("usage: marginplay <file | HTTP://address>\n");
	const int W = 1920, H = 1200; /* the panel, as SurfaceFlinger has it (landscape) */
	const char *src = argv[1];
	int isURL = 0;
	for (const char *s = src; *s; s++)
		if (s[0] == ':' && s[1] == '/' && s[2] == '/') { isURL = 1; break; }

	void *utils = lib("libutils.so"), *binder = lib("libbinder.so"), *gui = lib("libgui.so");
	void *media = lib("libmedia.so");

	typedef void (*ctor_t)(void *);
	typedef void (*ref_t)(const void *, const void *);
	typedef void (*str8_t)(void *, const char *);
	typedef sp (*self_t)();
	typedef void (*void_t)(void *);
	typedef sp (*create_t)(void *, const void *, u32, u32, int, u32);
	typedef void (*static_t)();
	typedef void (*close_t)(bool);
	typedef int (*setlayer_t)(void *, int);
	typedef int (*show_t)(void *);
	typedef sp (*getsurface_t)(const void *);
	typedef int (*setsize_t)(void *, u32, u32);
	typedef int (*setposf_t)(void *, float, float);
	typedef int (*setposi_t)(void *, int, int);
	typedef int (*setmatrix_t)(void *, float, float, float, float);
	typedef int (*setcrop_t)(void *, const Rect *);
	str8_t String8 = (str8_t)need(utils, "_ZN7android7String8C1EPKc");
	ref_t incStrong = (ref_t)need(utils, "_ZNK7android7RefBase9incStrongEPKv");
	self_t procSelf = (self_t)need(binder, "_ZN7android12ProcessState4selfEv");
	void_t startThreadPool = (void_t)need(binder, "_ZN7android12ProcessState15startThreadPoolEv");
	ctor_t newClient = (ctor_t)need(gui, "_ZN7android21SurfaceComposerClientC1Ev");
	create_t createSurface = (create_t)need(gui, "_ZN7android21SurfaceComposerClient13createSurfaceERKNS_7String8Ejjij");
	static_t openTx = (static_t)need(gui, "_ZN7android21SurfaceComposerClient21openGlobalTransactionEv");
	close_t closeTx = (close_t)need(gui, "_ZN7android21SurfaceComposerClient22closeGlobalTransactionEb");
	setlayer_t setLayer = (setlayer_t)need(gui, "_ZN7android14SurfaceControl8setLayerEi");
	show_t show = (show_t)need(gui, "_ZN7android14SurfaceControl4showEv");
	show_t hide = (show_t)need(gui, "_ZN7android14SurfaceControl4hideEv");
	getsurface_t getSurface = (getsurface_t)need(gui, "_ZNK7android14SurfaceControl10getSurfaceEv");
	setsize_t setSize = (setsize_t)need(gui, "_ZN7android14SurfaceControl7setSizeEjj");
	/* Android 4.2 has setPosition(int, int) only; the float one came with 4.3 (2026-12-04: asking
	 * for the float one alone stopped the helper at start). */
	setposf_t setPosF = (setposf_t)dlsym(gui, "_ZN7android14SurfaceControl11setPositionEff");
	setposi_t setPosI = (setposi_t)dlsym(gui, "_ZN7android14SurfaceControl11setPositionEii");
	if (!setPosF && !setPosI) fail("no SurfaceControl::setPosition\n");
	setmatrix_t setMatrix = (setmatrix_t)dlsym(gui, "_ZN7android14SurfaceControl9setMatrixEffff");
	setcrop_t setCrop = (setcrop_t)dlsym(gui, "_ZN7android14SurfaceControl7setCropERKNS_4RectE");
	if (!setMatrix) say("# no SurfaceControl::setMatrix: the picture can't be turned\n");
	if (!setCrop) say("# no SurfaceControl::setCrop: the controls layer shows whole\n");
	getsurface_t getST = (getsurface_t)either(gui, "_ZN7android7Surface17getSurfaceTextureEv",
		"_ZNK7android7Surface17getSurfaceTextureEv", "_ZNK7android20SurfaceTextureClient19getISurfaceTextureEv");

	typedef int (*fd_t)(void *, int, long long, long long);
	typedef int (*url_t)(void *, const char *, const void *);
	typedef int (*st_t)(void *, const sp *);
	typedef int (*call_t)(void *);
	typedef int (*geti_t)(void *, int *);
	typedef int (*seti_t)(void *, int);
	typedef int (*vol_t)(void *, float, float);
	ctor_t mpNew = (ctor_t)need(media, "_ZN7android11MediaPlayerC1Ev");
	fd_t setFD = (fd_t)need(media, "_ZN7android11MediaPlayer13setDataSourceEixx");
	url_t setURL = (url_t)need(media, "_ZN7android11MediaPlayer13setDataSourceEPKcPKNS_11KeyedVectorINS_7String8ES4_EE");
	st_t setST = (st_t)need(media, "_ZN7android11MediaPlayer22setVideoSurfaceTextureERKNS_2spINS_15ISurfaceTextureEEE");
	call_t prepare = (call_t)need(media, "_ZN7android11MediaPlayer7prepareEv");
	call_t start = (call_t)need(media, "_ZN7android11MediaPlayer5startEv");
	call_t pause = (call_t)need(media, "_ZN7android11MediaPlayer5pauseEv");
	call_t stop = (call_t)need(media, "_ZN7android11MediaPlayer4stopEv");
	seti_t seekTo = (seti_t)need(media, "_ZN7android11MediaPlayer6seekToEi");
	vol_t setVolume = (vol_t)need(media, "_ZN7android11MediaPlayer9setVolumeEff");
	geti_t getPos = (geti_t)need(media, "_ZN7android11MediaPlayer18getCurrentPositionEPi");
	geti_t getDur = (geti_t)need(media, "_ZN7android11MediaPlayer11getDurationEPi");
	geti_t getVW = (geti_t)need(media, "_ZN7android11MediaPlayer13getVideoWidthEPi");
	geti_t getVH = (geti_t)need(media, "_ZN7android11MediaPlayer14getVideoHeightEPi");
	call_t isPlaying = (call_t)need(media, "_ZN7android11MediaPlayer9isPlayingEv");

	sp proc = procSelf();
	if (!proc.p) fail("ProcessState::self() returned nothing\n");
	startThreadPool(proc.p); /* mediaserver's answers (prepared, errors) come in on it */

	/* The music stream's volume, on a thread of its own (a stall there must not stop the film). */
	soundLibs[0] = binder, soundLibs[1] = media, soundLibs[2] = utils;
	unsigned long th;
	if (pthread_create(&th, 0, soundSetup, 0) != 0) say("# couldn't start the volume thread\n");

	/* The layers: the film's, and Margin's controls above it. Hidden until "show". */
	void *client = calloc(1, 1024);
	newClient(client);
	incStrong(client, client);
	char name[16], uiName[16];
	String8(name, "marginplay");
	String8(uiName, "marginplay-ui");
	sp video = createSurface(client, name, W, H, 2 /* RGBX_8888 */, 0);
	if (!video.p) fail("createSurface returned nothing (is SurfaceFlinger running?)\n");
	sp ui = createSurface(client, uiName, W, H, 1 /* RGBA_8888 */, 0);
	if (!ui.p) fail("createSurface (controls) returned nothing\n");
	openTx();
	setLayer(video.p, 0x40000002);
	setLayer(ui.p, 0x40000003);
	hide(video.p);
	hide(ui.p);
	closeTx(false);
	sp surface = getSurface(video.p);
	if (!surface.p) fail("getSurface returned nothing\n");
	sp st = getST(surface.p);
	if (!st.p) fail("no ISurfaceTexture for the layer\n");
	sp uiSurface = getSurface(ui.p);
	ANativeWindow *uiWin = uiSurface.p ? windowOf(uiSurface.p) : 0;
	if (!uiWin) say("# no window for the controls layer: controls won't show over the film\n");
	unsigned char *mirror = (unsigned char *)calloc(W * H, 4); /* the controls, as Margin sent them */
	int uiReady = 0, uiLocked = 0, uiGL = 0; /* uiGL: 1 drawn with the GPU, -1 can't draw */
	say("ready\n");

	/* The player. Its constructor asks AudioFlinger for a session (mediaserver must be up). */
	unsigned mpSize = 4096;
	void *mp = calloc(1, mpSize);
	mpNew(mp);
	void *rb = refBaseOf(mp, mpSize);
	if (!rb) fail("couldn't find the player's reference count\n");
	incStrong(rb, mp); /* ours: it lives until we exit */
	int err;
	if (isURL) {
		err = setURL(mp, src, 0);
	} else {
		int fd = open(src, 0 /* O_RDONLY */);
		if (fd < 0) fail("can't open %s\n", src);
		long long size = lseek64(fd, 0, 2 /* SEEK_END */);
		lseek64(fd, 0, 0);
		err = setFD(mp, fd, 0, size);
	}
	if (err) fail("setDataSource: %d\n", err);
	err = setST(mp, &st);
	if (err) fail("setVideoSurfaceTexture: %d\n", err);
	long t0 = ms();
	err = prepare(mp);
	if (err) fail("prepare: %d\n", err);
	int vw = 0, vh = 0, dur = 0;
	getVW(mp, &vw);
	getVH(mp, &vh);
	getDur(mp, &dur);
	say("prepared %d %d %d %ld\n", vw, vh, dur, ms() - t0);

	pl.mp = mp, pl.start = start, pl.pause = pause, pl.stop = stop, pl.isPlaying = isPlaying;
	pl.seekTo = seekTo, pl.getPos = getPos, pl.setVolume = setVolume;
	unsigned long plth;
	pthread_create(&plth, 0, playerLoop, 0);

	char line[128];
	int uiShow = 0; /* the GPU's texture changed: show it once nothing more is waiting */
	for (;;) {
		struct pollfd pf = {0, 1 /* POLLIN */, 0};
		if (poll(&pf, 1, uiShow ? 0 : 1000) <= 0) {
			if (uiShow) glUIShow(), uiShow = 0;
			continue;
		}
		if (!readLine(line, sizeof line)) break; /* Margin is gone */
		int a[5] = {0, 0, 0, 0, 0};
		int n = args(line, a, 5);
		if (is(line, "quit")) {
			break;
		} else if (is(line, "start")) {
			pl.wantPlay = 1;
		} else if (is(line, "pause")) {
			pl.wantPlay = 0;
		} else if (is(line, "seek") && n >= 1) {
			pl.wantSeek = a[0] < 0 ? 0 : a[0];
		} else if (is(line, "vol") && n >= 1) {
			pl.wantVol = a[0] < 0 ? 0 : a[0];
		} else if (is(line, "show") || is(line, "hide")) {
			int on = is(line, "show");
			openTx();
			(on ? show : hide)(video.p);
			if (!on) hide(ui.p);
			closeTx(false);
		} else if (is(line, "rect") && n >= 4 && a[2] > 0 && a[3] > 0) {
			/* Turned half a turn (Playbox's Flip): the matrix turns about the layer's position,
			 * so the position becomes the far corner. */
			int px = a[0], py = a[1];
			openTx();
			setSize(video.p, a[2], a[3]);
			if (n >= 5 && a[4] && setMatrix) {
				setMatrix(video.p, -1, 0, 0, -1);
				px = a[0] + a[2], py = a[1] + a[3];
			} else {
				if (setMatrix) setMatrix(video.p, 1, 0, 0, 1);
			}
			if (setPosI) setPosI(video.p, px, py);
			else setPosF(video.p, px, py);
			closeTx(false);
		} else if (is(line, "ui") && n >= 4) {
			int x = a[0], y = a[1], w = a[2], h = a[3];
			if (x < 0 || y < 0 || w <= 0 || h <= 0 || x + w > W || y + h > H) fail("ui: bad rectangle %s\n", line);
			for (int r = 0; r < h; r++)
				if (!readFull(mirror + ((y + r) * W + x) * 4, w * 4)) exit(0);
			if (!uiWin) continue;
			if (uiGL == 1) {
				glUIUpload(mirror, W, y, h);
				uiShow = 1;
				if (!uiLocked++) say("# controls drawn on the GPU\n");
				continue;
			}
			if (uiGL < 0) continue;
			if (!uiReady) {
				/* What ANativeWindow_lock would do, step by step, so a failure says which:
				 * connect for the processor, buffers it can write, RGBA, the panel's size. */
				uiReady = 1;
				int c = uiWin->perform(uiWin, 13 /* API_CONNECT */, 2 /* NATIVE_WINDOW_API_CPU */);
				if (c) { /* connected already (-EINVAL)? Whatever holds it, nothing else should. */
					int gone = 0;
					for (int api = 1; api <= 4; api++)
						if (!uiWin->perform(uiWin, 14 /* API_DISCONNECT */, api)) gone = api;
					int c2 = uiWin->perform(uiWin, 13, 2);
					say("# controls layer: connect %d, disconnected api %d, connect again %d\n", c, gone, c2);
					c = c2;
				}
				int u = uiWin->perform(uiWin, 0 /* SET_USAGE */, 0x33 /* SW_READ_OFTEN | SW_WRITE_OFTEN */);
				int f = uiWin->perform(uiWin, 9 /* SET_BUFFERS_FORMAT */, 1 /* RGBA_8888 */);
				int d = uiWin->perform(uiWin, 8 /* SET_BUFFERS_DIMENSIONS */, W, H);
				say("# controls layer: connect %d, usage %d, format %d, size %d\n", c, u, f, d);
			}
			WindowBuffer b;
			ARect dirty = {x, y, x + w, y + h};
			if ((err = uiWin->perform(uiWin, 11 /* LOCK */, &b, &dirty))) {
				/* The processor can't have it: let go of the layer and draw with the GPU. */
				int dc = uiWin->perform(uiWin, 14 /* API_DISCONNECT */, 2 /* CPU */);
				uiGL = glUI(uiWin, W, H) == 0 ? 1 : -1;
				say("# controls lock: %d; disconnect %d; on the GPU: %s\n", err, dc, uiGL == 1 ? "yes" : "no");
				if (uiGL == 1) {
					glUIUpload(mirror, W, 0, H); /* everything so far */
					uiShow = 1;
					uiLocked++;
				}
				continue;
			}
			if (!uiLocked++) say("# controls drawn: buffer %dx%d stride %d format %d\n", b.width, b.height, b.stride, b.format);
			/* The lock may ask for more than was sent (a fresh buffer): the mirror has it all. */
			int l = dirty.left < 0 ? 0 : dirty.left, t = dirty.top < 0 ? 0 : dirty.top;
			int rr = dirty.right > b.width ? b.width : dirty.right, bb = dirty.bottom > b.height ? b.height : dirty.bottom;
			if (rr > W) rr = W;
			if (bb > H) bb = H;
			for (int r = t; r < bb; r++)
				memcpy((char *)b.bits + (r * b.stride + l) * 4, mirror + (r * W + l) * 4, (rr - l) * 4);
			uiWin->perform(uiWin, 12 /* UNLOCK_AND_POST */);
		} else if (is(line, "uicrop") && n >= 4) {
			openTx();
			if (a[2] <= 0 || a[3] <= 0) {
				hide(ui.p);
			} else {
				Rect r = {a[0], a[1], a[0] + a[2], a[1] + a[3]};
				if (setCrop) setCrop(ui.p, &r);
				show(ui.p);
			}
			closeTx(false);
		}
	}
	/* Stopped by the player's thread; if Android's player keeps it waiting, leave anyway: the
	 * media server lets go of a player whose process is gone. */
	pl.quit = 1;
	for (int i = 0; i < 100 && !pl.stopped; i++) usleep(15000);
	exit(0);
}
