/*
 * btperm: the "permission" service for marginbt (2026-12-05).
 *
 * marginbt tells Android's audio policy that the earbuds are there with
 * AudioSystem::setDeviceConnectionState. mediaserver first asks system_server's "permission"
 * service whether the caller holds MODIFY_AUDIO_SETTINGS (even for root), and system_server
 * doesn't run under Margin: the call waited for ever (tablet logcat 2026-12-05 14:43:35,
 * "Waiting to check permission android.permission.MODIFY_AUDIO_SETTINGS from uid=0"), so the
 * sound stayed on the speaker. It only got through when a film's marginplay happened to register
 * its own permission service, and that one goes away with the film. So marginbt registers one too
 * (the same yes-saying BBinder as marginplay's), before each routing and every few seconds while
 * it runs. Compiled as C++ (sp<T> returns use a hidden pointer the callee pops), linked into
 * marginbt (build.sh).
 */
typedef unsigned int u32;

extern "C" {
int snprintf(char *, unsigned, const char *, ...);
long write(int, const void *, unsigned);
long read(int, void *, unsigned);
int pipe(int *);
void *calloc(unsigned, unsigned);
void *dlopen(const char *, int);
void *dlsym(void *, const char *);
int usleep(unsigned);
}

#define say(...) do { char out_[300]; int n_ = snprintf(out_, sizeof out_, __VA_ARGS__); if (n_ > 0) write(1, out_, n_); } while (0)

struct sp {
	void *p;
	sp() : p(0) {}
	~sp() {}
};

/* A word read through a pipe: EFAULT (not a crash) for memory that isn't there. */
static int peek(u32 addr, u32 *w, unsigned n) {
	static int fd[2] = {-1, -1};
	static volatile int busy;
	while (__sync_lock_test_and_set(&busy, 1)) usleep(100);
	int ok = 0;
	if (fd[0] >= 0 || pipe(fd) == 0) {
		long r = write(fd[1], (const void *)addr, n * 4);
		if (r > 0) ok = read(fd[0], w, r) == r && r == (long)(n * 4);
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
		if (w[2] == (u32)((char *)obj + o)) return (char *)obj + o;
	}
	return 0;
}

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

typedef void (*ctor_t)(void *);
typedef void (*s16_t)(void *, const char *);
typedef int (*wptr_t)(void *, const void *);
typedef sp (*self_t)();
typedef sp (*ctxobj_t)(void *, const sp *);
typedef int (*transact_t)(void *, u32, const void *, void *, u32);
typedef void (*ref_t)(const void *, const void *);
typedef void (*void_t)(void *);

static void *obj;      /* our BBinder */
static void *sm;       /* servicemanager (handle 0) */
static ctor_t parcelNew;
static void_t freeData; /* Parcel::freeData: reuse the two parcels (else a little leaks a call) */
static wptr_t token, str16, strong;
static transact_t bpTransact;
typedef sp (*rsb_t)(const void *);
static rsb_t readStrong;
static s16_t String16;
static int ready = -1; /* -1 not tried, 0 failed, 1 ok */

/* btPermInit loads what's needed, starts the binder thread pool (the permission questions come
 * in on it) and makes the BBinder. 0 = ready. */
extern "C" int btPermInit(void) {
	if (ready >= 0) return ready ? 0 : -1;
	ready = 0;
	void *binder = dlopen("libbinder.so", 0), *utils = dlopen("libutils.so", 0);
	if (!binder || !utils) { say("# permission service: no libbinder/libutils\n"); return -1; }
	ctor_t bbinderNew = (ctor_t)dlsym(binder, "_ZN7android7BBinderC1Ev");
	void *onT = dlsym(binder, "_ZN7android7BBinder10onTransactEjRKNS_6ParcelEPS1_j");
	parcelNew = (ctor_t)dlsym(binder, "_ZN7android6ParcelC1Ev");
	freeData = (void_t)dlsym(binder, "_ZN7android6Parcel8freeDataEv");
	token = (wptr_t)dlsym(binder, "_ZN7android6Parcel19writeInterfaceTokenERKNS_8String16E");
	str16 = (wptr_t)dlsym(binder, "_ZN7android6Parcel13writeString16ERKNS_8String16E");
	strong = (wptr_t)dlsym(binder, "_ZN7android6Parcel17writeStrongBinderERKNS_2spINS_7IBinderEEE");
	writeInt32 = (int (*)(void *, int))dlsym(binder, "_ZN7android6Parcel10writeInt32Ei");
	self_t procSelf = (self_t)dlsym(binder, "_ZN7android12ProcessState4selfEv");
	void_t startThreadPool = (void_t)dlsym(binder, "_ZN7android12ProcessState15startThreadPoolEv");
	ctxobj_t ctxObj = (ctxobj_t)dlsym(binder, "_ZN7android12ProcessState16getContextObjectERKNS_2spINS_7IBinderEEE");
	bpTransact = (transact_t)dlsym(binder, "_ZN7android8BpBinder8transactEjRKNS_6ParcelEPS1_j");
	readStrong = (rsb_t)dlsym(binder, "_ZNK7android6Parcel16readStrongBinderEv");
	String16 = (s16_t)dlsym(utils, "_ZN7android8String16C1EPKc");
	ref_t incStrong = (ref_t)dlsym(utils, "_ZNK7android7RefBase9incStrongEPKv");
	if (!bbinderNew || !onT || !parcelNew || !token || !str16 || !strong || !writeInt32 || !procSelf ||
		!startThreadPool || !ctxObj || !bpTransact || !String16 || !incStrong || !readStrong) {
		say("# permission service: a function is missing\n");
		return -1;
	}
	obj = calloc(1, 256);
	bbinderNew(obj);
	static u32 table[120];
	u32 vt = *(u32 *)obj;
	if (!peek(vt - 8 * 4, table, 120)) { say("# permission service: can't read BBinder's table\n"); return -1; }
	int k = -1;
	for (int i = 8; i < 120; i++)
		if (table[i] == (u32)onT) { k = i; break; }
	if (k < 0) { say("# permission service: onTransact not in BBinder's table\n"); return -1; }
	origOnTransact = (int (*)(void *, u32, const void *, void *, u32))onT;
	table[k] = (u32)permOnTransact;
	*(u32 *)obj = (u32)&table[8];
	void *rb = refBaseOf(obj, 256);
	if (!rb) { say("# permission service: no RefBase in the BBinder\n"); return -1; }
	incStrong(rb, obj); /* ours, for good */
	sp proc = procSelf();
	if (!proc.p) { say("# permission service: no ProcessState\n"); return -1; }
	startThreadPool(proc.p);
	sp none;
	sp s = ctxObj(proc.p, &none);
	if (!s.p) { say("# permission service: no service manager\n"); return -1; }
	sm = s.p; /* kept by ProcessState's handle table for good */
	ready = 1;
	return 0;
}

/* btPermRegister (re)registers "permission" with servicemanager: a film's marginplay may have
 * put its own there, which goes away when the film ends. 0 = registered. */
extern "C" int btPermRegister(void) {
	if (btPermInit() != 0) return -1;
	static void *data, *reply;
	if (data && freeData) {
		freeData(data);
		freeData(reply);
	} else {
		data = calloc(1, 512), reply = calloc(1, 512); /* no freeData: a little leaks each call */
		parcelNew(data);
		parcelNew(reply);
	}
	char ifname[16], name[16];
	String16(ifname, "android.os.IServiceManager");
	String16(name, "permission");
	sp me;
	me.p = obj;
	token(data, ifname);
	str16(data, name);
	strong(data, &me);
	writeInt32(data, 0); /* not for isolated processes */
	return bpTransact(sm, 3 /* ADD_SERVICE */, data, reply, 0);
}

/* btPermPresent: servicemanager has a "permission" service (ours, or a film's marginplay's).
 * CHECK_SERVICE (2) answers at once (GET_SERVICE waits for it). -1 = couldn't ask. */
extern "C" int btPermPresent(void) {
	if (btPermInit() != 0) return -1;
	static void *data, *reply;
	if (data && freeData) {
		freeData(data);
		freeData(reply);
	} else {
		data = calloc(1, 512), reply = calloc(1, 512);
		parcelNew(data);
		parcelNew(reply);
	}
	char ifname[16], name[16];
	String16(ifname, "android.os.IServiceManager");
	String16(name, "permission");
	token(data, ifname);
	str16(data, name);
	if (bpTransact(sm, 2 /* CHECK_SERVICE */, data, reply, 0) != 0) return -1;
	sp b = readStrong(reply); /* its reference is kept: one count on the same proxy, no memory */
	return b.p != 0;
}

/* btPermEnsure registers ours only when none is there. Registering again over a live one made
 * servicemanager "OVERRIDE" it and drop the old handle each time (tablet logcat 2026-12-05
 * 15:16, every 5 s: "ALREADY REGISTERED, OVERRIDE", "service 'permission' died"). */
extern "C" int btPermEnsure(void) {
	int have = btPermPresent();
	if (have == 1) return 0;
	return btPermRegister();
}

extern "C" int btPermAnswered(void) { return permAnswered; }
