package accelerator

// MUSADriverSmokeScript asks the MUSA driver for one named card, creates a
// context on it and allocates 4 KiB. The allocation is the point: it proves a
// context on this card is usable, not merely that mthreads-gmi can print its
// health.
//
// The card is named by its PCIe address rather than by an index or an
// environment variable. Neither MUSA tool honours any *_VISIBLE_DEVICES when
// choosing which device nodes to open (see internal/accelerator/mthreads.go),
// so an index would be whatever the driver enumerated and the check could
// drift onto another card; muDeviceGetByPCIBusId cannot.
//
// It uses ctypes so the static agent neither links MUSA nor gains a
// build-time dependency on it, and it loads the host's own driver library —
// the same file the device grant binds into a container — so a host whose
// library is a placeholder is reported as the host's problem.
//
// Every failure is graded where it happens. A failure before the card is
// named is the host's and says nothing about this card. A failure while
// taking the card is the card's. A failure while giving it back is neither:
// the card has already answered the question.
const MUSADriverSmokeScript = `import ctypes, os


def report(marker, detail, code):
    print("%s: %s" % (marker, detail), flush=True)
    raise SystemExit(code)


def unavailable(detail):
    report("MUSA_DRIVER_SMOKE_UNAVAILABLE", detail, 10)


def card_failed(detail):
    report("MUSA_DRIVER_SMOKE_CARD_FAILED", detail, 1)


library = os.environ["MUSA_SMOKE_LIBRARY"]
address = os.environ["MUSA_SMOKE_PCI_ADDRESS"]
try:
    lib = ctypes.CDLL(library)
except OSError as exc:
    unavailable("%s did not load: %s" % (library, exc))

for name, argtypes in (
    ("muInit", [ctypes.c_uint]),
    ("muDeviceGetByPCIBusId", [ctypes.POINTER(ctypes.c_int), ctypes.c_char_p]),
    ("muCtxCreate_v2", [ctypes.POINTER(ctypes.c_void_p), ctypes.c_uint, ctypes.c_int]),
    ("muMemAlloc_v2", [ctypes.POINTER(ctypes.c_ulonglong), ctypes.c_size_t]),
    ("muMemFree_v2", [ctypes.c_ulonglong]),
    ("muCtxDestroy_v2", [ctypes.c_void_p]),
):
    try:
        entry = getattr(lib, name)
    except AttributeError:
        unavailable("%s has no %s" % (library, name))
    entry.argtypes = argtypes
    entry.restype = ctypes.c_int

rc = lib.muInit(0)
if rc:
    unavailable("muInit=%d" % rc)
device = ctypes.c_int()
rc = lib.muDeviceGetByPCIBusId(ctypes.byref(device), address.encode())
if rc:
    unavailable("muDeviceGetByPCIBusId(%s)=%d" % (address, rc))
context = ctypes.c_void_p()
rc = lib.muCtxCreate_v2(ctypes.byref(context), 0, device)
if rc:
    card_failed("muCtxCreate_v2=%d" % rc)
allocation = ctypes.c_ulonglong()
rc = lib.muMemAlloc_v2(ctypes.byref(allocation), 4096)
if rc:
    card_failed("muMemAlloc_v2=%d" % rc)
for name, call in (
    ("muMemFree_v2", lambda: lib.muMemFree_v2(allocation)),
    ("muCtxDestroy_v2", lambda: lib.muCtxDestroy_v2(context)),
):
    rc = call()
    if rc:
        print("MUSA_DRIVER_SMOKE_TEARDOWN: %s=%d" % (name, rc), flush=True)
print("MUSA_DRIVER_SMOKE_OK: %s" % address, flush=True)
`
