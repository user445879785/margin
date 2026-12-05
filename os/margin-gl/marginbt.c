/*
 * marginbt: Bluetooth through Android's own stack (2026-12-05, user: "I just need to connect my
 * Soundcore K20i earbuds").
 *
 * The kernel has no Bluetooth stack (no hci core), but Android's userspace one is on the tablet:
 * /system/lib/hw/bluetooth.default.so (bluedroid, with the chip's firmware loading through
 * libbt-hci and /system/etc/bluetooth) and audio.a2dp.default.so (the earbud sound path under
 * AudioFlinger). Android's Java Bluetooth service normally drives the stack through
 * hardware/libhardware's bluetooth.h; this helper does the same from C, run on Android's side
 * like marginplay (margin-init bt, bt_linux.go).
 *
 * stdin, one command a line:  enable | disable | scan | stop | bond <mac> | unbond <mac> |
 *                             connect <mac> | disconnect <mac> | route <mac> | unroute <mac> | quit
 * stdout, one event a line:   state <0/1> | disc <0/1> | found <mac> <class hex> <rssi> <name> |
 *   bond <mac> <0 none/1 bonding/2 bonded> | a2dp <mac> <0..3> | audio <mac> <0..2> |
 *   acl <mac> <0 connected/1 disconnected> | routed <mac> <status> | "# ..." notes
 * The struct layouts below are Android 4.2's bluetooth.h written out by hand (no headers here).
 */
typedef unsigned char u8;
typedef unsigned int u32;
typedef unsigned short u16;

extern int snprintf(char *, unsigned, const char *, ...);
extern long write(int, const void *, unsigned);
extern long read(int, void *, unsigned);
extern void *dlopen(const char *, int);
extern void *dlsym(void *, const char *);
extern const char *dlerror(void);
extern void *memset(void *, int, unsigned);
extern void *memcpy(void *, const void *, unsigned);
extern int usleep(unsigned);
extern void exit(int);
extern int chmod(const char *, unsigned);
extern int pthread_create(unsigned long *, const void *, void *(*)(void *), void *);
/* btperm.cpp: the yes-saying "permission" service mediaserver asks before routing */
extern int btPermInit(void);
extern int btPermRegister(void);
extern int btPermEnsure(void);
extern int btPermAnswered(void);

typedef struct { u8 b[6]; } addr_t;
typedef struct { int type; int len; void *val; } prop_t;
typedef struct { u8 pin[16]; } pin_t;

#define EV(...) do { char _b[320]; int _n = snprintf(_b, sizeof _b, __VA_ARGS__); if (_n > 0) write(1, _b, _n); } while (0)
#define MAC(a) (a)->b[0], (a)->b[1], (a)->b[2], (a)->b[3], (a)->b[4], (a)->b[5]

typedef struct {
	unsigned size;
	void (*adapter_state)(int);
	void (*adapter_props)(int, int, prop_t *);
	void (*remote_props)(int, addr_t *, int, prop_t *);
	void (*device_found)(int, prop_t *);
	void (*discovery_state)(int);
	void (*pin_request)(addr_t *, void *, u32);
	void (*ssp_request)(addr_t *, void *, u32, int, u32);
	void (*bond_state)(int, addr_t *, int);
	void (*acl_state)(int, addr_t *, int);
	void (*thread_evt)(int);
	void (*dut_mode)(u16, u8, u8 *, u8);
	void *spare[4];
} callbacks_t;

typedef struct {
	unsigned size;
	int (*init)(callbacks_t *);
	int (*enable)(void);
	int (*disable)(void);
	void (*cleanup)(void);
	int (*get_adapter_properties)(void);
	int (*get_adapter_property)(int);
	int (*set_adapter_property)(const prop_t *);
	int (*get_remote_device_properties)(addr_t *);
	int (*get_remote_device_property)(addr_t *, int);
	int (*set_remote_device_property)(addr_t *, const prop_t *);
	int (*get_remote_service_record)(addr_t *, void *);
	int (*get_remote_services)(addr_t *);
	int (*start_discovery)(void);
	int (*cancel_discovery)(void);
	int (*create_bond)(const addr_t *);
	int (*remove_bond)(const addr_t *);
	int (*cancel_bond)(const addr_t *);
	int (*pin_reply)(const addr_t *, u8, u8, pin_t *);
	int (*ssp_reply)(const addr_t *, int, u8, u32);
	const void *(*get_profile_interface)(const char *);
} bt_if_t;

typedef struct { unsigned size; void (*connection_state)(int, addr_t *); void (*audio_state)(int, addr_t *); } avcb_t;
typedef struct {
	unsigned size;
	int (*init)(avcb_t *);
	int (*connect)(addr_t *);
	int (*disconnect)(addr_t *);
	void (*cleanup)(void);
} av_if_t;

/* hw_module_t / hw_device_t, just far enough to reach get_bluetooth_interface */
typedef struct hwm hwm_t;
typedef struct { u32 tag, version; hwm_t *module; u32 reserved[12]; int (*close)(void *); } hwd_t;
typedef struct { int (*open)(const hwm_t *, const char *, hwd_t **); } hwmeth_t;
struct hwm { u32 tag; unsigned short mver, hver; const char *id, *name, *author; hwmeth_t *methods; void *dso; u32 reserved[25]; };
typedef struct { hwd_t common; const bt_if_t *(*get_bluetooth_interface)(void); } btdev_t;

static const bt_if_t *bt;
static const av_if_t *av;
typedef int (*setconn_t)(u32, u32, const char *);
static setconn_t setConn;

static void on_state(int s) { EV("state %d\n", s); }
static void on_disc(int s) { EV("disc %d\n", s); }
static void on_found(int n, prop_t *p) {
	char name[256] = "";
	addr_t a; u32 cod = 0; int rssi = 0, have = 0, i;
	memset(&a, 0, sizeof a);
	for (i = 0; i < n; i++) {
		if (p[i].type == 1 && p[i].len > 0 && p[i].len < 249) { memcpy(name, p[i].val, p[i].len); name[p[i].len] = 0; }
		else if (p[i].type == 2 && p[i].len >= 6) { memcpy(&a, p[i].val, 6); have = 1; }
		else if (p[i].type == 4 && p[i].len >= 4) memcpy(&cod, p[i].val, 4);
		else if (p[i].type == 11 && p[i].len >= 1) rssi = *(signed char *)p[i].val;
	}
	if (have) EV("found %02X:%02X:%02X:%02X:%02X:%02X %x %d %s\n", MAC(&a), cod, rssi, name[0] ? name : "-");
}
static void on_remote(int st, addr_t *a, int n, prop_t *p) {
	int i;
	for (i = 0; i < n; i++)
		if (p[i].type == 1 && p[i].len > 0 && p[i].len < 249) {
			char name[256]; memcpy(name, p[i].val, p[i].len); name[p[i].len] = 0;
			EV("found %02X:%02X:%02X:%02X:%02X:%02X 0 0 %s\n", MAC(a), name);
		}
}
static void on_pin(addr_t *a, void *name, u32 cod) {
	pin_t pin; memset(&pin, 0, sizeof pin); memcpy(pin.pin, "0000", 4);
	EV("# pin requested by %02X:%02X:%02X:%02X:%02X:%02X, answering 0000\n", MAC(a));
	bt->pin_reply(a, 1, 4, &pin);
}
static void on_ssp(addr_t *a, void *name, u32 cod, int variant, u32 key) {
	EV("# pairing request (variant %d), accepting\n", variant);
	bt->ssp_reply(a, variant, 1, key);
}
static void on_bond(int st, addr_t *a, int state) { EV("bond %02X:%02X:%02X:%02X:%02X:%02X %d\n", MAC(a), state); }
static void on_acl(int st, addr_t *a, int state) { EV("acl %02X:%02X:%02X:%02X:%02X:%02X %d\n", MAC(a), state); }
static void on_thread(int e) {}
static void on_av_conn(int s, addr_t *a) { EV("a2dp %02X:%02X:%02X:%02X:%02X:%02X %d\n", MAC(a), s); }
static void on_av_audio(int s, addr_t *a) { EV("audio %02X:%02X:%02X:%02X:%02X:%02X %d\n", MAC(a), s); }

static int hexv(char c) { return c >= '0' && c <= '9' ? c - '0' : c >= 'a' && c <= 'f' ? c - 'a' + 10 : c >= 'A' && c <= 'F' ? c - 'A' + 10 : -1; }
static int parseMac(const char *s, addr_t *a) {
	int i;
	for (i = 0; i < 6; i++) {
		int h = hexv(s[i * 3]), l = hexv(s[i * 3 + 1]);
		if (h < 0 || l < 0 || (i < 5 && s[i * 3 + 2] != ':')) return -1;
		a->b[i] = (u8)(h * 16 + l);
	}
	return 0;
}
static int same(const char *line, const char *word) {
	while (*word) if (*line++ != *word++) return 0;
	return *line == 0 || *line == ' ';
}

typedef int (*setidx_t)(int, int, u32);
static setidx_t setIdx;

/* Routing runs on a thread of its own: AudioSystem waits as long as it takes for mediaserver's
 * audio policy to be there, and the command loop must keep answering meanwhile. One request is
 * kept (the newest). */
static volatile int routeWant; /* 0 none, 1 route, 2 unroute */
static char routeMac[18];

static void doRoute(const char *mac, int on) {
	int r, p;
	if (!setConn) { EV("routed %s -1 (no AudioSystem call)\n", mac); return; }
	/* mediaserver asks system_server's "permission" service first; without one (no system_server
	 * here) the call waits for ever. */
	p = btPermEnsure();
	/* AUDIO_DEVICE_OUT_BLUETOOTH_A2DP = 0x80; AUDIO_POLICY_DEVICE_STATE_AVAILABLE = 1 */
	r = setConn(0x80, on ? 1 : 0, mac);
	if (on && r == -38 /* INVALID_OPERATION: already there (or its output didn't open) */) {
		setConn(0x80, 0, mac); /* say it went, then came back: the policy opens its output again */
		r = setConn(0x80, 1, mac);
	}
	if (on && setIdx) {
		setIdx(3 /* MUSIC */, 15, 0x80);
		setIdx(3, 15, 0x40000000 /* default */);
	}
	EV("routed %s %d (permission service %d, %d checks answered)\n", mac, r, p, btPermAnswered());
}

static void *routeLoop(void *x) {
	for (;;) {
		int w = __sync_lock_test_and_set(&routeWant, 0);
		char mac[18];
		if (!w) { usleep(50000); continue; }
		memcpy(mac, routeMac, sizeof mac);
		doRoute(mac, w == 1);
	}
	return 0;
}

static void route(const char *mac, int on) {
	int i;
	for (i = 0; i < 17 && mac[i]; i++) routeMac[i] = mac[i];
	routeMac[i] = 0;
	__sync_lock_test_and_set(&routeWant, on ? 1 : 2);
}

/* keeper: the A2DP sockets the stack makes (root-owned, in a folder of user bluetooth, group
 * net_bt_stack) must be reachable by mediaserver (user media, not in net_bt_stack), whose
 * audio.a2dp.default sends the sound through them; and "permission" is registered again when it
 * is gone (a film's marginplay replaces ours, and its one dies with the film). */
static void *keeper(void *x) {
	int n;
	for (n = 0;; n++) {
		chmod("/data/misc/bluedroid", 0771);
		chmod("/data/misc/bluedroid/.a2dp_ctrl", 0666);
		chmod("/data/misc/bluedroid/.a2dp_data", 0666);
		if (n % 5 == 0) btPermEnsure();
		usleep(1000000);
	}
	return 0;
}

int main() {
	static callbacks_t cb;
	void *hw, *lm;
	int (*getmod)(const char *, const hwm_t **);
	const hwm_t *m = 0; hwd_t *dev = 0; int r;
	char line[200]; int n = 0;

	hw = dlopen("libhardware.so", 2);
	getmod = hw ? dlsym(hw, "hw_get_module") : 0;
	if (!getmod) { EV("error no libhardware (%s)\n", dlerror()); return 1; }
	lm = dlopen("libmedia.so", 2);
	setConn = lm ? (setconn_t)dlsym(lm, "_ZN7android11AudioSystem24setDeviceConnectionStateEj24audio_policy_dev_state_tPKc") : 0;
	EV("# AudioSystem::setDeviceConnectionState %s\n", setConn ? "found" : "MISSING");
	setIdx = lm ? (setidx_t)dlsym(lm, "_ZN7android11AudioSystem20setStreamVolumeIndexE19audio_stream_type_tij") : 0;
	EV("# permission service: %s\n", btPermInit() == 0 && btPermEnsure() == 0 ? "there" : "NOT registered");
	{
		unsigned long th;
		if (pthread_create(&th, 0, routeLoop, 0) != 0 || pthread_create(&th, 0, keeper, 0) != 0)
			EV("# couldn't start a thread\n");
	}

	r = getmod("bluetooth", &m);
	if (r || !m) { EV("error hw_get_module bluetooth: %d (%s)\n", r, dlerror()); return 1; }
	r = m->methods->open(m, "bluetooth_interface", &dev);
	if (r || !dev) { EV("error open bluetooth_interface: %d\n", r); return 1; }
	bt = ((btdev_t *)dev)->get_bluetooth_interface();
	if (!bt) { EV("error no bluetooth interface\n"); return 1; }
	EV("# bluetooth interface, size %u (expected 92 or 84)\n", bt->size);
	if (bt->size < 84) { EV("error interface too small, struct layout differs\n"); return 1; }

	cb.size = sizeof cb;
	cb.adapter_state = on_state; cb.remote_props = on_remote; cb.device_found = on_found;
	cb.discovery_state = on_disc; cb.pin_request = on_pin; cb.ssp_request = on_ssp;
	cb.bond_state = on_bond; cb.acl_state = on_acl; cb.thread_evt = on_thread;
	r = bt->init(&cb);
	EV("# init -> %d\n", r);
	{
		static avcb_t avcb;
		avcb.size = sizeof avcb; avcb.connection_state = on_av_conn; avcb.audio_state = on_av_audio;
		av = bt->get_profile_interface("a2dp");
		r = av ? av->init(&avcb) : -1;
		EV("# a2dp interface %s, init -> %d\n", av ? "found" : "MISSING", r);
	}
	EV("ready\n");

	for (;;) {
		char c; long k = read(0, &c, 1);
		addr_t a;
		if (k <= 0) break;
		if (c != '\n') { if (n < (int)sizeof line - 1) line[n++] = c; continue; }
		line[n] = 0; n = 0;
		if (same(line, "quit")) break;
		else if (same(line, "enable")) EV("# enable -> %d\n", bt->enable());
		else if (same(line, "disable")) EV("# disable -> %d\n", bt->disable());
		else if (same(line, "scan")) EV("# scan -> %d\n", bt->start_discovery());
		else if (same(line, "stop")) EV("# stop -> %d\n", bt->cancel_discovery());
		else if (line[0] && line[0] != ' ' && n == 0) {
			const char *arg = line; while (*arg && *arg != ' ') arg++; while (*arg == ' ') arg++;
			if (parseMac(arg, &a)) { EV("# bad address: %s\n", line); continue; }
			if (same(line, "bond")) EV("# bond -> %d\n", bt->create_bond(&a));
			else if (same(line, "unbond")) EV("# unbond -> %d\n", bt->remove_bond(&a));
			else if (same(line, "connect")) EV("# a2dp connect -> %d\n", av ? av->connect(&a) : -1);
			else if (same(line, "disconnect")) EV("# a2dp disconnect -> %d\n", av ? av->disconnect(&a) : -1);
			else if (same(line, "route")) route(arg, 1);
			else if (same(line, "unroute")) route(arg, 0);
			else EV("# unknown command: %s\n", line);
		}
	}
	if (av) av->cleanup();
	bt->cleanup();
	return 0;
}
