package cronitor

import (
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
)

// Go has no goroutine-local storage, and the only portable way to tell
// goroutines apart is to format a stack trace and read the id from it, which
// takes about 10 microseconds. A scope is tied to the call stack instead.
//
// binding.call gives the binding a number and calls it through a chain of
// marker functions that spells the number, one hexadecimal digit a frame.
// currentBinding walks the callers of the calling goroutine
// (runtime.Callers, about a microsecond, and only while something is bound)
// and reads the number back from the marker frames it finds.
//
// So a scope is current exactly where the stack says so: on the goroutine
// that called RunWithScope, until fn returns. A goroutine started inside
// starts with an empty stack and has no scope, whatever its creator serves
// by then, and nothing is left bound when a pooled goroutine goes on to the
// next request.

// binding is one call of RunWithScope or Go: a scope bound to the goroutine
// that runs fn.
type binding struct {
	scope *Scope
	fn    func()
	// serving is whether the goroutine serves the request of the scope
	// (RunWithScope), as opposed to work started with Go.
	serving bool
	// route is the request whose route pattern this goroutine reads; see
	// httpRequestRef. Only the goroutine of the binding uses the field.
	route *httpRequestRef
}

var (
	boundMu sync.RWMutex
	// boundByNumber holds the bindings whose fn is running.
	boundByNumber = map[uint]*binding{}
	// freeNumbers are numbers of bindings that returned, lowest last, so
	// numbers stay short. nextNumber is the lowest number never given out.
	freeNumbers []uint
	nextNumber  uint
	// boundCount is len(boundByNumber): lookups skip the stack walk at 0.
	boundCount atomic.Int64
)

// call runs b.fn with b.scope bound to the calling goroutine.
func (b *binding) call() {
	if b.scope == nil || !marksUsable {
		b.run()
		return
	}
	if b.serving {
		b.route = b.scope.claimRoute(b)
	}
	boundMu.Lock()
	var number uint
	if last := len(freeNumbers) - 1; last >= 0 {
		number, freeNumbers = freeNumbers[last], freeNumbers[:last]
	} else {
		number, nextNumber = nextNumber, nextNumber+1
	}
	boundByNumber[number] = b
	boundMu.Unlock()
	boundCount.Add(1)

	returned := false
	defer b.unbind(number, &returned)
	markBegin(number, b)
	returned = true
}

// unbind ends the binding. When fn did not return, a panic or
// runtime.Goexit is unwinding: the marker frames stay on the stack while
// outer deferred functions run, so the number is retired. Given out again,
// it would make those functions find the scope of another request.
func (b *binding) unbind(number uint, returned *bool) {
	if b.route != nil {
		b.route.remember()
	}
	boundMu.Lock()
	delete(boundByNumber, number)
	if *returned {
		freeNumbers = append(freeNumbers, number)
	}
	boundMu.Unlock()
	boundCount.Add(-1)
}

// run is what the marker frames call. A panic in fn is sent while the scope
// is still bound, and raised again.
func (b *binding) run() {
	if b.serving {
		defer RecoverAndRepanic(withScope(b.scope))
	} else {
		defer RecoverAndRepanic()
	}
	b.fn()
}

// currentBinding is the innermost binding on the stack of the calling
// goroutine, or nil.
func currentBinding() *binding {
	if boundCount.Load() == 0 {
		return nil
	}
	var (
		first  [96]uintptr
		number uint
		digits bool
	)
	// A stack deeper than first is read in larger and larger pieces.
	for pcs, skip := first[:], 1; skip < maxStackDepth; pcs = make([]uintptr, 4*len(pcs)) {
		n := runtime.Callers(skip, pcs)
		skip += n
		for _, pc := range pcs[:n] {
			// pc is a return address; the call is the instruction before.
			if pc--; pc < markLo || pc >= markHi {
				continue
			}
			fn := runtime.FuncForPC(pc)
			if fn == nil {
				continue
			}
			switch value, isMark := markValues[fn.Entry()]; {
			case !isMark:
			case value != markBeginValue:
				number, digits = number<<4|uint(value), true
			default:
				if digits {
					boundMu.RLock()
					b := boundByNumber[number]
					boundMu.RUnlock()
					if b != nil {
						return b
					}
				}
				number, digits = 0, false
			}
		}
		if n < len(pcs) {
			break
		}
	}
	return nil
}

// boundScope is the scope bound to the calling goroutine, or nil.
func boundScope() *Scope {
	if b := currentBinding(); b != nil {
		return b.scope
	}
	return nil
}

// The marker functions. markBegin is the outermost frame of a number and
// the digits follow, least significant first, so reading the stack from the
// newest frame gives the most significant digit first and markBegin last.
// A marker only calls markNext, which is never inlined: one frame of a
// marker is one program counter in its code, whatever the compiler inlines
// elsewhere.

//go:noinline
func markBegin(number uint, b *binding) { markDigits[number&15](number>>4, b) }

//go:noinline
func markNext(rest uint, b *binding) {
	if rest == 0 {
		b.run()
		return
	}
	markDigits[rest&15](rest>>4, b)
}

//go:noinline
func mark0(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark1(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark2(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark3(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark4(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark5(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark6(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark7(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark8(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func mark9(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func markA(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func markB(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func markC(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func markD(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func markE(rest uint, b *binding) { markNext(rest, b) }

//go:noinline
func markF(rest uint, b *binding) { markNext(rest, b) }

const (
	markBeginValue = 16
	// markSpan is more than the code size of a marker function.
	markSpan = 1024
)

var (
	markDigits [16]func(rest uint, b *binding)
	// markValues maps the entry address of a marker function to its digit,
	// or to markBeginValue.
	markValues = map[uintptr]int{}
	// markLo and markHi bound the code of the marker functions, so that a
	// stack walk looks up only the few frames that can be markers.
	markLo, markHi uintptr
	// marksUsable is false when the marker functions cannot be told apart.
	// Scopes are then never bound, and everything uses the global scope.
	marksUsable bool
)

func init() {
	markDigits = [16]func(uint, *binding){
		mark0, mark1, mark2, mark3, mark4, mark5, mark6, mark7,
		mark8, mark9, markA, markB, markC, markD, markE, markF,
	}
	register := func(fn func(uint, *binding), value int) {
		entry := reflect.ValueOf(fn).Pointer()
		markValues[entry] = value
		if markLo == 0 || entry < markLo {
			markLo = entry
		}
		if entry+markSpan > markHi {
			markHi = entry + markSpan
		}
	}
	register(markBegin, markBeginValue)
	for digit, fn := range markDigits {
		register(fn, digit)
	}
	marksUsable = len(markValues) == len(markDigits)+1
}
