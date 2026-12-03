/*
 * marginplay: a film played the way Android plays it (2026-12-03, user: "when it had Android I
 * watched 1080p 60 fps; use the same way Android does").
 *
 * Android didn't decode films on the processor: its media player (libmedia's MediaPlayer,
 * served by mediaserver: stagefright, the chip's own video decoder through OMX, AudioFlinger
 * for the sound) decoded on the video hardware and posted the frames to a SurfaceFlinger layer,
 * which the display hardware scales. This helper asks for exactly that: a layer of its own on
 * top of Margin's, and a MediaPlayer playing into it, from a file descriptor (no permission
 * check: an http address would need system_server's permission service, which isn't running).
 *
 *   marginplay <file> [seconds]
 *
 * Needs SurfaceFlinger and mediaserver running (margin-init hwplay sees to it). Prints what it
 * does on stdout, then the position every half second, and stops after [seconds] (default 30)
 * or at the end of the film. Exiting takes the layer away. Built like marginsf (build.sh).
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
void *dlopen(const char *, int);
void *dlsym(void *, const char *);
const char *dlerror(void);
void exit(int);
int usleep(unsigned);
int clock_gettime(int, void *);
}

static char out[512];
#define say(...) do { int n_ = snprintf(out, sizeof out, __VA_ARGS__); write(1, out, n_); } while (0)
#define fail(...) do { say("marginplay: " __VA_ARGS__); exit(1); } while (0)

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
static int num(const char *s) {
	int n = 0;
	while (*s >= '0' && *s <= '9') n = n * 10 + (*s++ - '0');
	return n;
}
static long ms() {
	struct { long s, ns; } t;
	clock_gettime(1 /* CLOCK_MONOTONIC */, &t);
	return t.s * 1000 + t.ns / 1000000;
}

/* RefBase's layout (Android 4.2): a vtable pointer, then mRefs, a weakref_impl laid out as
 * mStrong, mWeak, mBase (the RefBase it belongs to), mFlags. MediaPlayer reaches RefBase
 * through virtual inheritance, so where its RefBase part sits isn't known here: it's the word
 * pair whose mRefs points back at it, with a fresh object's counts (strong 1<<28, weak 0). */
/* Words in the object that aren't pointers can look like one (2026-12-03: the float 1.0f,
 * 0x3f800000, a default volume, was followed into unmapped memory: SIGSEGV). So a candidate is
 * copied through a pipe first: the kernel answers EFAULT for memory that isn't there. */
static int peek(u32 addr, u32 *w, unsigned n) {
	static int fd[2] = {-1, -1};
	if (fd[0] < 0 && pipe(fd) != 0) return 0;
	if (write(fd[1], (const void *)addr, n * 4) != (long)(n * 4)) return 0;
	return read(fd[0], w, n * 4) == (long)(n * 4);
}
/* The back pointer (mBase == this part) is what identifies it; the counts are only reported
 * (2026-12-03, order 0004: no match with the counts required and a 1024-byte window). With
 * show set, every word that points at readable memory is printed, to see the layout. */
static void *refBaseOf(void *obj, unsigned size, int show) {
	for (unsigned o = 0; o + 8 <= size; o += 4) {
		u32 refs = *(u32 *)((char *)obj + o + 4);
		if (refs < 0x10000 || (refs & 3)) continue;
		u32 w[4];
		if (!peek(refs, w, 4)) continue;
		if (show)
			say("  +%u: %08x -> %08x %08x %08x %08x\n", o + 4, refs, w[0], w[1], w[2], w[3]);
		else if (w[2] == (u32)((char *)obj + o)) {
			say("RefBase at +%u: strong %08x weak %08x flags %08x\n", o, w[0], w[1], w[3]);
			return (char *)obj + o;
		}
	}
	return 0;
}

int main(int argc, char **argv) {
	if (argc < 2) fail("usage: marginplay <file> [seconds]\n");
	int seconds = argc > 2 ? num(argv[2]) : 30;
	const int W = 1920, H = 1200; /* the panel, as SurfaceFlinger has it (landscape) */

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
	getsurface_t getSurface = (getsurface_t)need(gui, "_ZNK7android14SurfaceControl10getSurfaceEv");
	setsize_t setSize = (setsize_t)need(gui, "_ZN7android14SurfaceControl7setSizeEjj");
	setposf_t setPos = (setposf_t)dlsym(gui, "_ZN7android14SurfaceControl11setPositionEff");
	getsurface_t getST = (getsurface_t)either(gui, "_ZN7android7Surface17getSurfaceTextureEv",
		"_ZNK7android7Surface17getSurfaceTextureEv", "_ZNK7android20SurfaceTextureClient19getISurfaceTextureEv");

	typedef int (*fd_t)(void *, int, long long, long long);
	typedef int (*st_t)(void *, const sp *);
	typedef int (*call_t)(void *);
	typedef int (*geti_t)(void *, int *);
	ctor_t mpNew = (ctor_t)need(media, "_ZN7android11MediaPlayerC1Ev");
	fd_t setFD = (fd_t)need(media, "_ZN7android11MediaPlayer13setDataSourceEixx");
	st_t setST = (st_t)need(media, "_ZN7android11MediaPlayer22setVideoSurfaceTextureERKNS_2spINS_15ISurfaceTextureEEE");
	call_t prepare = (call_t)need(media, "_ZN7android11MediaPlayer7prepareEv");
	call_t start = (call_t)need(media, "_ZN7android11MediaPlayer5startEv");
	call_t stop = (call_t)need(media, "_ZN7android11MediaPlayer4stopEv");
	geti_t getPos = (geti_t)need(media, "_ZN7android11MediaPlayer18getCurrentPositionEPi");
	geti_t getDur = (geti_t)need(media, "_ZN7android11MediaPlayer11getDurationEPi");
	geti_t getVW = (geti_t)need(media, "_ZN7android11MediaPlayer13getVideoWidthEPi");
	geti_t getVH = (geti_t)need(media, "_ZN7android11MediaPlayer14getVideoHeightEPi");
	call_t isPlaying = (call_t)need(media, "_ZN7android11MediaPlayer9isPlayingEv");
	say("libraries found\n");

	int fd = open(argv[1], 0 /* O_RDONLY */);
	if (fd < 0) fail("can't open %s\n", argv[1]);
	long long size = lseek64(fd, 0, 2 /* SEEK_END */);
	lseek64(fd, 0, 0);
	say("file: %s, %lld bytes\n", argv[1], size);

	sp proc = procSelf();
	if (!proc.p) fail("ProcessState::self() returned nothing\n");
	startThreadPool(proc.p); /* mediaserver's answers (prepared, errors) come in on it */

	/* The layer: full screen, above Margin's (0x40000001), black until the first frame. */
	void *client = calloc(1, 1024);
	newClient(client);
	incStrong(client, client);
	char name[16];
	String8(name, "marginplay");
	sp control = createSurface(client, name, W, H, 2 /* RGBX_8888 */, 0);
	if (!control.p) fail("createSurface returned nothing (is SurfaceFlinger running?)\n");
	openTx();
	setLayer(control.p, 0x40000002);
	show(control.p);
	closeTx(false);
	sp surface = getSurface(control.p);
	if (!surface.p) fail("getSurface returned nothing\n");
	sp st = getST(surface.p);
	if (!st.p) fail("no ISurfaceTexture for the layer\n");
	say("layer up\n");

	/* The player. Its constructor asks AudioFlinger for a session (mediaserver must be up). */
	unsigned mpSize = 4096;
	void *mp = calloc(1, mpSize);
	long t0 = ms();
	mpNew(mp);
	void *rb = refBaseOf(mp, mpSize, 0);
	if (!rb) {
		say("player object at %08x; words pointing at readable memory:\n", (u32)mp);
		refBaseOf(mp, mpSize, 1);
		fail("couldn't find the player's reference count\n");
	}
	incStrong(rb, mp); /* ours: it lives until we exit */
	say("player made in %ld ms (RefBase at +%d)\n", ms() - t0, (int)((char *)rb - (char *)mp));
	int err = setFD(mp, fd, 0, size);
	if (err) fail("setDataSource: error %d\n", err);
	err = setST(mp, &st);
	if (err) fail("setVideoSurfaceTexture: error %d\n", err);
	t0 = ms();
	err = prepare(mp);
	if (err) fail("prepare: error %d\n", err);
	int vw = 0, vh = 0, dur = 0;
	getVW(mp, &vw);
	getVH(mp, &vh);
	getDur(mp, &dur);
	say("prepared in %ld ms: %dx%d, %d s\n", ms() - t0, vw, vh, dur / 1000);

	/* The film's shape, as large as fits, centred (the hardware scales each frame to the layer). */
	if (vw > 0 && vh > 0) {
		int lw = W, lh = W * vh / vw;
		if (lh > H) lh = H, lw = H * vw / vh;
		lw &= ~1, lh &= ~1;
		openTx();
		setSize(control.p, lw, lh);
		if (setPos) setPos(control.p, (W - lw) / 2, (H - lh) / 2);
		closeTx(false);
		say("layer %dx%d at %d,%d\n", lw, lh, (W - lw) / 2, (H - lh) / 2);
	}
	err = start(mp);
	if (err) fail("start: error %d\n", err);
	say("playing\n");
	long end = ms() + seconds * 1000L;
	int last = -1, still = 0;
	while (ms() < end) {
		usleep(500000);
		int pos = 0;
		getPos(mp, &pos);
		say("t %d.%d s%s\n", pos / 1000, pos % 1000 / 100, isPlaying(mp) ? "" : " (not playing)");
		still = pos == last ? still + 1 : 0;
		last = pos;
		if (still >= 6) { say("stopped moving\n"); break; }
	}
	stop(mp);
	say("done\n");
	exit(0);
}
