"""Generates the Blaise ports of 200 Juliet C/C++ 1.3 cases.

Juliet itself is generated from source x sink templates; this mirrors that:
a source (where the tainted value comes from) and a sink (the flawed use,
and its fix) are combined into one faulty and one healthy Blaise function.
"""
import glob
import os
import sys
import textwrap

sys.path.insert(0, os.path.dirname(__file__))
import helpers  # noqa: E402

JULIET = sys.argv[1]
REPO = sys.argv[2]

CASES = []


def body(s):
    return textwrap.dedent(s).strip('\n').split('\n')


def add(cwe, variant, klass, bad, good, test, where='unproven', note='', decl=(), proj='juliet'):
    """bad/good/test are full item texts with @ standing for the case name."""
    stem_glob = os.path.join(JULIET, 'CWE%d_*' % cwe, '**', 'CWE%d_*__%s_01.c*' % (cwe, variant))
    found = glob.glob(stem_glob, recursive=True)
    assert len(found) == 1, (cwe, variant, found)
    name = 'cwe%d_%s_01' % (cwe, variant.lower())
    CASES.append(dict(cwe=cwe, variant=variant, klass=klass, name=name,
                      file=os.path.basename(found[0]), where=where, note=note, proj=proj,
                      bad=textwrap.dedent(bad).strip('\n'), good=textwrap.dedent(good).strip('\n'),
                      test=textwrap.dedent(test).strip('\n'), decl=tuple(decl)))


def fn(suffix, params, ret, lines, clauses=()):
    head = 'fn @_%s(%s)' % (suffix, params)
    if ret:
        head += ' -> ' + ret
    ind = '\n'.join('  ' + l for l in lines)
    if clauses:
        return head + '\n' + '\n'.join('  ' + c for c in clauses) + '\n{\n' + ind + '\n}'
    return head + ' {\n' + ind + '\n}'


# ---------------------------------------------------------------- sources

def lcg(seed):
    return (seed * 1103515245 + 12345) & 0xFFFFFFFF


def signed(x, bits):
    x &= (1 << bits) - 1
    return x - (1 << bits) if x >> (bits - 1) else x


RAND = {
    'I32': lambda s: signed(lcg(s), 32),
    'I8': lambda s: signed(lcg(s), 8),
    'I16': lambda s: signed(lcg(s), 16),
    'I64': lambda s: signed((lcg(s) << 32) | lcg((s + 1) & 0xFFFFFFFF), 64),
    'U32': lcg,
}

SEEDS = [1, 2, 3, 7, 12]


class Source:
    """Where `data` comes from. args(sample) is the call's argument text and
    value(sample) the value `data` then has."""

    def __init__(self, kind, ty='I32', literal=None):
        self.kind, self.ty, self.literal = kind, ty, literal
        if kind == 'fgets':
            self.params = 'line: Text[max 14]'
            if ty == 'I16':
                self.setup = ['let data = input.to_short(input.atoi(line))']
            else:
                self.setup = ['let data = input.atoi(line)']
        elif kind == 'fscanf':
            self.params, self.setup = 'data: ' + ty, []
        elif kind == 'rand':
            self.params = 'seed: U32'
            self.setup = ['let data = input.rand_%s(seed)' % ty.lower()]
        elif kind == 'connect_socket':
            self.params = 'packet: Bytes[max 14]'
            if ty == 'I16':
                self.setup = ['let data = input.to_short(input.atoi_bytes(packet))']
            else:
                self.setup = ['let data = input.atoi_bytes(packet)']
        else:
            self.params, self.setup = '', ['let data: %s = %d' % (ty, literal)]

    def samples(self, values):
        if self.kind == 'rand':
            return SEEDS
        if self.literal is not None:
            return [self.literal]
        return values

    def value(self, sample):
        return RAND[self.ty](sample) if self.kind == 'rand' else sample

    def args(self, sample):
        if self.kind == 'fgets':
            return '"%d"' % sample
        if self.kind == 'connect_socket':
            return '[' + ', '.join(str(ord(c)) for c in str(sample)) + ']'
        if self.literal is not None:
            return ''
        return str(sample)


def combine(cwe, variant, klass, src, sink, note='', decl=()):
    """sink: dict(ret_bad, bad, ret_good, good, expect, samples, fallible)."""
    bad = fn('bad', src.params, sink['ret_bad'], src.setup + sink['bad'], sink.get('clauses', ()))
    good = fn('good', src.params, sink['ret_good'], src.setup + sink['good'], sink.get('clauses', ()))
    lines = []
    for k, s in enumerate(src.samples(sink['samples'])):
        want = sink['expect'](src.value(s))
        if sink.get('fallible'):
            lines.append('let r%d = @_good(%s) else fail' % (k, src.args(s)))
            lines.append('expect r%d == %s' % (k, want))
        else:
            lines.append('expect @_good(%s) == %s' % (src.args(s), want))
    test = 'test "@ good" {\n' + '\n'.join('  ' + l for l in lines) + '\n}'
    add(cwe, variant, klass, bad, good, test, note=note, decl=tuple(decl) + tuple(sink.get('decl', ())))


def some(v):
    return 'some(%d)' % v


# ------------------------------------------------- array index sinks

def idx_write(missing):
    cond = 'data >= 0' if missing == 'upper' else 'data < 10'
    flaw = 'the upper bound is not checked' if missing == 'upper' else 'the lower bound is not checked'
    return dict(
        ret_bad='I32',
        bad=body('''
            var buffer: Array[I32, 10] = filled(0)
            // FLAW: %s
            if %s {
              buffer[data] = 1
            }
            return buffer[0]''' % (flaw, cond)),
        ret_good='Int in 0..=10',
        good=body('''
            var buffer: Array[I32, 10] = filled(0)
            // FIX: both bounds are checked
            if data >= 0 && data < 10 {
              buffer[data] = 1
            }
            var hits: Int in 0..=10 = 0
            for x in buffer {
              if x == 1 { hits = hits + 1 }
            }
            return hits'''),
        expect=lambda v: '1' if 0 <= v < 10 else '0',
        samples=[7, 10, -1, 2147483647, 0])


def idx_read(missing):
    cond = 'data >= 0' if missing == 'upper' else 'data < 10'
    flaw = 'the upper bound is not checked' if missing == 'upper' else 'the lower bound is not checked'
    return dict(
        ret_bad='I32',
        bad=body('''
            let buffer: Array[I32, 10] = [0, 10, 20, 30, 40, 50, 60, 70, 80, 90]
            // FLAW: %s
            if %s {
              return buffer[data]
            }
            return -1''' % (flaw, cond)),
        ret_good='I32',
        good=body('''
            let buffer: Array[I32, 10] = [0, 10, 20, 30, 40, 50, 60, 70, 80, 90]
            // FIX: both bounds are checked
            if data >= 0 && data < 10 {
              return buffer[data]
            }
            return -1'''),
        expect=lambda v: str(v * 10) if 0 <= v < 10 else '-1',
        samples=[7, 10, -1, 2147483647, 0])


ALLOC_ERROR = 'error AllocError { OutOfMemory }'


def heap_idx_write():
    return dict(
        ret_bad='I32 or AllocError',
        bad=body('''
            var buffer: List[I32] = []
            for i in 0..10 {
              buffer.push(0) else fail OutOfMemory
            }
            // FLAW: the upper bound is not checked
            if data >= 0 {
              buffer[data] = 1
            }
            return buffer[0]'''),
        ret_good='Int in 0..=1 or AllocError',
        good=body('''
            var buffer: List[I32] = []
            for i in 0..10 {
              buffer.push(0) else fail OutOfMemory
            }
            // FIX: the index is checked against the length the list has
            if data >= 0 && data < buffer.len {
              buffer[data] = 1
              return 1
            }
            return 0'''),
        expect=lambda v: '1' if 0 <= v < 10 else '0',
        samples=[7, 10, -1, 2147483647],
        fallible=True, decl=[ALLOC_ERROR])


W = 'Out-of-bounds write'
R = 'Out-of-bounds read'

for kind, lit in [('fgets', None), ('fscanf', None), ('large', 10), ('rand', None), ('connect_socket', None)]:
    combine(121, 'CWE129_' + kind, W, Source(kind, literal=lit), idx_write('upper'))
for kind, lit in [('fgets', None), ('fscanf', None), ('large', 10), ('rand', None)]:
    combine(122, 'c_CWE129_' + kind, W, Source(kind, literal=lit), heap_idx_write(),
            note='heap buffer as a growable list')
for kind, lit in [('fgets', None), ('fscanf', None), ('negative', -5), ('rand', None), ('connect_socket', None)]:
    combine(124, 'CWE839_' + kind, W, Source(kind, literal=lit), idx_write('lower'))
for kind, lit in [('fgets', None), ('fscanf', None), ('large', 10), ('rand', None), ('connect_socket', None)]:
    combine(126, 'CWE129_' + kind, R, Source(kind, literal=lit), idx_read('upper'))
for kind, lit in [('fgets', None), ('fscanf', None), ('negative', -5), ('rand', None), ('connect_socket', None)]:
    combine(127, 'CWE839_' + kind, R, Source(kind, literal=lit), idx_read('lower'))


# ------------------------------------------------- buffer copy cases

def plain(cwe, variant, klass, ret_bad, bad, ret_good, good, want, note='', decl=(), fallible=False, where='unproven',
          bad_test=None, clauses=()):
    b = fn('bad', '', ret_bad, body(bad), clauses)
    g = fn('good', '', ret_good, body(good), clauses)
    if fallible:
        t = 'test "@ good" {\n  let r = @_good() else fail\n  expect r == %s\n}' % want
    else:
        t = 'test "@ good" {\n  expect @_good() == %s\n}' % want
    if bad_test:
        t = textwrap.dedent(bad_test).strip('\n') + '\n\n' + t
    add(cwe, variant, klass, b, g, t, note=note, decl=decl, where=where)


A99, A49, C99 = 'A' * 99, 'A' * 49, 'C' * 99
SRC11 = '[65, 65, 65, 65, 65, 65, 65, 65, 65, 65, 0]'

plain(121, 'CWE131_loop', W, 'I32', '''
    // FLAW: room for 10 bytes, not for 10 ints: two elements
    var data: Array[I32, 2] = filled(0)
    let source: Array[I32, 10] = filled(0)
    for i in 0..10 {
      data[i] = source[i]
    }
    return data[0]''', 'I32', '''
    // FIX: room for 10 ints
    var data: Array[I32, 10] = filled(7)
    let source: Array[I32, 10] = filled(0)
    for i in 0..10 {
      data[i] = source[i]
    }
    return data[0]''', '0')

plain(121, 'CWE131_memcpy', W, 'Int in 0..=2', '''
    // FLAW: room for 10 bytes, not for 10 ints: two elements
    var data: List[I32, max 2] = []
    let source: Array[I32, 10] = filled(0)
    data.append(source) else return 0
    return data.len''', 'Int in 0..=10', '''
    // FIX: room for 10 ints
    var data: List[I32, max 10] = []
    let source: Array[I32, 10] = filled(0)
    data.append(source) else return 0
    return data.len''', '10')

plain(121, 'CWE193_char_declare_cpy', W, 'Int in 0..=10', '''
    // FLAW: no room for the terminator
    var data: Bytes[max 10] = []
    let source: Array[U8, 11] = %s
    data.append(source) else return 0
    return data.len''' % SRC11, 'Int in 0..=11', '''
    // FIX: one more byte, for the terminator
    var data: Bytes[max 11] = []
    let source: Array[U8, 11] = %s
    data.append(source) else return 0
    return data.len''' % SRC11, '11', note='C string kept as bytes with its NUL')

plain(121, 'CWE193_char_declare_loop', W, 'U8', '''
    // FLAW: no room for the terminator
    var data: Array[U8, 10] = filled(0)
    let source: Array[U8, 11] = %s
    for i in 0..source.len {
      data[i] = source[i]
    }
    return data[0]''' % SRC11, 'U8', '''
    // FIX: one more byte, for the terminator
    var data: Array[U8, 11] = filled(0)
    let source: Array[U8, 11] = %s
    for i in 0..source.len {
      data[i] = source[i]
    }
    return data[0]''' % SRC11, '65', note='C string kept as bytes with its NUL')

plain(121, 'CWE193_char_declare_memcpy', W, 'Int in 0..=10', '''
    // FLAW: no room for the terminator
    var data: Bytes[max 10] = []
    let source: Array[U8, 11] = %s
    var n: Int in 0..=10 = 0
    while n < 10 && source[n] != 0 {
      n = n + 1
    }
    // strlen(source) + 1 bytes
    data.append(source[0..n + 1])
    return data.len''' % SRC11, 'Int in 0..=11', '''
    // FIX: one more byte, for the terminator
    var data: Bytes[max 11] = []
    let source: Array[U8, 11] = %s
    var n: Int in 0..=10 = 0
    while n < 10 && source[n] != 0 {
      n = n + 1
    }
    data.append(source[0..n + 1]) else return 0
    return data.len''' % SRC11, '11', note='C string kept as bytes with its NUL')

for elem, ty, fill in [('char', 'U8', '67'), ('int', 'I32', '0'), ('int64_t', 'I64', '0'),
                       ('struct', 'input.TwoInts', 'input.TwoInts { int_one: 0, int_two: 0 }')]:
    first = {'char': ('U8', 'data[0]', '67'), 'int': ('I32', 'data[0]', '0'), 'int64_t': ('I64', 'data[0]', '0'),
             'struct': ('I32', 'data[0].int_one', '0')}[elem]
    start = fill.replace('0', '1').replace('67', '1')
    plain(121, 'CWE805_%s_declare_loop' % elem, W, first[0], '''
        // FLAW: the destination is the small buffer
        var data: Array[%s, 50] = filled(%s)
        let source: Array[%s, 100] = filled(%s)
        for i in 0..100 {
          data[i] = source[i]
        }
        return %s''' % (ty, start, ty, fill, first[1]), first[0], '''
        // FIX: the destination is as large as the source
        var data: Array[%s, 100] = filled(%s)
        let source: Array[%s, 100] = filled(%s)
        for i in 0..100 {
          data[i] = source[i]
        }
        return %s''' % (ty, start, ty, fill, first[1]), first[2])
    if elem == 'int64_t':
        continue
    plain(121, 'CWE805_%s_declare_memcpy' % elem, W, 'Int in 0..=50', '''
        // FLAW: the destination is the small buffer
        var data: List[%s, max 50] = []
        let source: Array[%s, 100] = filled(%s)
        data.append(source) else return 0
        return data.len''' % (ty, ty, fill), 'Int in 0..=100', '''
        // FIX: the destination is as large as the source
        var data: List[%s, max 100] = []
        let source: Array[%s, 100] = filled(%s)
        data.append(source) else return 0
        return data.len''' % (ty, ty, fill), '100')

plain(121, 'CWE805_char_declare_ncat', W, 'Int in 0..=50', '''
    // FLAW: the destination is the small buffer
    var data: Text[max 50] = ""
    let source: Text[max 100] = "%s"
    data.append(source) else return 0
    return data.len''' % C99, 'Int in 0..=100', '''
    // FIX: the destination is as large as the source
    var data: Text[max 100] = ""
    let source: Text[max 100] = "%s"
    data.append(source) else return 0
    return data.len''' % C99, '99')

plain(121, 'CWE805_char_declare_ncpy', W, 'Int in 0..=50', '''
    // FLAW: the destination is the small buffer
    var data: Text[max 50] = ""
    let source: Text[max 100] = "%s"
    data = source
    return data.len''' % C99, 'Int in 0..=100', '''
    // FIX: the destination is as large as the source
    var data: Text[max 100] = ""
    let source: Text[max 100] = "%s"
    data = source
    return data.len''' % C99, '99')

plain(121, 'CWE805_char_declare_snprintf', W, 'Int in 0..=50', '''
    // FLAW: the destination is the small buffer
    var data: Text[max 50] = ""
    let source: Text[max 100] = "%s"
    data.append(source)
    return data.len''' % C99, 'Int in 0..=100', '''
    // FIX: the destination is as large as the source, and a failure is faced
    var data: Text[max 100] = ""
    let source: Text[max 100] = "%s"
    data.append(source) else return 0
    return data.len''' % C99, '99')

plain(121, 'CWE806_char_declare_loop', W, 'U8', '''
    // FLAW: the source is longer than the destination
    let data: Text[max 100] = "%s"
    var dest: Array[U8, 50] = filled(0)
    for i in 0..data.len {
      dest[i] = data[i]
    }
    return dest[0]''' % A99, 'U8', '''
    // FIX: the source is shorter than the destination
    let data: Text[max 100] = "%s"
    var dest: Array[U8, 50] = filled(0)
    for i in 0..data.len {
      dest[i] = data[i]
    }
    return dest[0]''' % A49, '65')

plain(121, 'CWE806_char_declare_memcpy', W, 'Int in 0..=50', '''
    let data: Array[U8, 100] = filled(65)
    var dest: Bytes[max 50] = []
    // FLAW: the 99 bytes of the source are copied
    dest.append(data[0..99]) else return 0
    return dest.len''', 'Int in 0..=50', '''
    let data: Array[U8, 100] = filled(65)
    var dest: Bytes[max 50] = []
    // FIX: the source holds 49 bytes
    dest.append(data[0..49]) else return 0
    return dest.len''', '49')

for v in ['ncat', 'ncpy', 'snprintf']:
    op_bad = {'ncat': 'dest.append(data) else return 0', 'ncpy': 'dest = data', 'snprintf': 'dest.append(data)'}[v]
    op_good = {'ncat': 'dest.append(data) else return 0', 'ncpy': 'dest = data', 'snprintf': 'dest.append(data) else return 0'}[v]
    plain(121, 'CWE806_char_declare_' + v, W, 'Int in 0..=50', '''
        // FLAW: the source is longer than the destination
        let data: Text[max 100] = "%s"
        var dest: Text[max 50] = ""
        %s
        return dest.len''' % (A99, op_bad), 'Int in 0..=50', '''
        // FIX: the source is shorter than the destination
        let data: Text[max 100] = "%s"
        var dest: Text[max 50] = ""
        %s
        return dest.len''' % (A49, op_good), '49')

CHAR_VOID = '''type CharVoid {
  char_first: Array[U8, 16]
  void_second: U64
}'''
plain(121, 'char_type_overrun_memcpy', W, 'U64', '''
    let source: Array[U8, 32] = filled(48)
    var s = CharVoid { char_first: filled(0), void_second: 7 }
    // FLAW: the size of the whole struct, 24 bytes, into its 16-byte field
    for i in 0..24 {
      s.char_first[i] = source[i]
    }
    return s.void_second''', 'U64', '''
    let source: Array[U8, 32] = filled(48)
    var s = CharVoid { char_first: filled(0), void_second: 7 }
    // FIX: the size of the field
    for i in 0..s.char_first.len {
      s.char_first[i] = source[i]
    }
    return s.void_second''', '7', decl=[CHAR_VOID], note='the neighbouring field cannot be reached at all')

for v in ['cat', 'cpy']:
    op = {'cat': 'data.append(source) else return 0', 'cpy': 'data = source'}[v]
    plain(121, 'dest_char_declare_' + v, W, 'Int in 0..=50', '''
        // FLAW: the destination is the small buffer
        var data: Text[max 50] = ""
        let source: Text[max 100] = "%s"
        %s
        return data.len''' % (C99, op), 'Int in 0..=100', '''
        // FIX: the destination is the large buffer
        var data: Text[max 100] = ""
        let source: Text[max 100] = "%s"
        %s
        return data.len''' % (C99, op), '99')
    op = {'cat': 'dest.append(data) else return 0', 'cpy': 'dest = data'}[v]
    plain(121, 'src_char_declare_' + v, W, 'Int in 0..=50', '''
        // FLAW: the source is longer than the destination
        let data: Text[max 100] = "%s"
        var dest: Text[max 50] = ""
        %s
        return dest.len''' % (A99, op), 'Int in 0..=50', '''
        // FIX: the source is shorter than the destination
        let data: Text[max 100] = "%s"
        var dest: Text[max 50] = ""
        %s
        return dest.len''' % (A49, op), '49')

for elem, ty, fill, first, want in [('char', 'U8', '67', 'data[0]', '67'), ('int', 'I32', '0', 'data[0]', '0'),
                                    ('struct', 'input.TwoInts', 'input.TwoInts { int_one: 0, int_two: 0 }',
                                     'data[0].int_one', '0')]:
    ret = 'U8' if elem == 'char' else 'I32'
    start = fill.replace('0', '1').replace('67', '1')
    plain(122, 'c_CWE805_%s_loop' % elem, W, ret + ' or AllocError', '''
        var data: List[%s] = []
        // FLAW: 50 elements are allocated
        for i in 0..50 {
          data.push(%s) else fail OutOfMemory
        }
        let source: Array[%s, 100] = filled(%s)
        for i in 0..100 {
          data[i] = source[i]
        }
        return %s''' % (ty, start, ty, fill, first), ret + ' or AllocError', '''
        var data: List[%s] = []
        // FIX: 100 elements are allocated
        for i in 0..100 {
          data.push(%s) else fail OutOfMemory
        }
        let source: Array[%s, 100] = filled(%s)
        for i in 0..100 {
          data[i] = source[i]
        }
        return %s''' % (ty, start, ty, fill, first), want, decl=[ALLOC_ERROR], fallible=True,
          note='heap buffer as a growable list')

plain(122, 'c_CWE806_char_loop', W, 'U8 or AllocError', '''
    var data: Bytes = []
    // FLAW: the source holds 99 bytes
    for i in 0..99 {
      data.push(65) else fail OutOfMemory
    }
    var dest: Array[U8, 50] = filled(0)
    for i in 0..data.len {
      dest[i] = data[i]
    }
    return dest[0]''', 'U8 or AllocError', '''
    var data: Bytes = []
    // FIX: the source holds 49 bytes
    for i in 0..49 {
      data.push(65) else fail OutOfMemory
    }
    var dest: Array[U8, 50] = filled(0)
    for i in 0..data.len {
      dest[i] = data[i]
    }
    return dest[0]''', '65', decl=[ALLOC_ERROR], fallible=True, note='heap buffer as a growable list')

plain(124, 'char_declare_loop', W, 'U8', '''
    var data_buffer: Array[U8, 100] = filled(65)
    let source: Array[U8, 100] = filled(67)
    // FLAW: data points 8 bytes before the buffer
    let base: Int in -8..=0 = -8
    for i in 0..100 {
      data_buffer[base + i] = source[i]
    }
    return data_buffer[0]''', 'U8', '''
    var data_buffer: Array[U8, 100] = filled(65)
    let source: Array[U8, 100] = filled(67)
    // FIX: data points at the buffer
    let base: Int in -8..=0 = 0
    for i in 0..100 {
      data_buffer[base + i] = source[i]
    }
    return data_buffer[0]''', '67', note='a pointer before the buffer is a negative base offset')

plain(124, 'char_declare_cpy', W, 'U8', '''
    var data_buffer: Array[U8, 100] = filled(65)
    var source: Array[U8, 100] = filled(67)
    source[99] = 0
    // FLAW: data points 8 bytes before the buffer
    let base: Int in -8..=0 = -8
    var i: Int in 0..=100 = 0
    while i < 100 && source[i] != 0 {
      data_buffer[base + i] = source[i]
      i = i + 1
    }
    return data_buffer[0]''', 'U8', '''
    var data_buffer: Array[U8, 100] = filled(65)
    var source: Array[U8, 100] = filled(67)
    source[99] = 0
    // FIX: data points at the buffer
    let base: Int in -8..=0 = 0
    var i: Int in 0..=100 = 0
    while i < 100 && source[i] != 0 {
      data_buffer[base + i] = source[i]
      i = i + 1
    }
    return data_buffer[0]''', '67', note='a pointer before the buffer is a negative base offset')

plain(126, 'CWE170_char_loop', R, 'Int in 0..=1000', '''
    let src: Array[U8, 150] = filled(65)
    var dest: Array[U8, 100] = filled(1)
    for i in 0..99 {
      dest[i] = src[i]
    }
    // FLAW: no terminator is written, and the print scans for one
    var n: Int in 0..=1000 = 0
    while dest[n] != 0 {
      n = n + 1
    }
    return n''', 'Int in 0..=100', '''
    let src: Array[U8, 150] = filled(65)
    var dest: Array[U8, 100] = filled(1)
    for i in 0..99 {
      dest[i] = src[i]
    }
    // FIX: the terminator is written, and the scan stops at the end
    dest[99] = 0
    var n: Int in 0..=100 = 0
    while n < dest.len && dest[n] != 0 {
      n = n + 1
    }
    return n''', '99', note='the scan for a terminator must be bounded to be accepted')

plain(126, 'CWE170_char_memcpy', R, 'Int in 0..=1000', '''
    let src: Array[U8, 150] = filled(65)
    var dest: Bytes[max 100] = []
    dest.append(src[0..99]) else return 0
    // FLAW: no terminator is written, and the print scans for one
    var n: Int in 0..=1000 = 0
    while dest[n] != 0 {
      n = n + 1
    }
    return n''', 'Int in 0..=100', '''
    let src: Array[U8, 150] = filled(65)
    var dest: Bytes[max 100] = []
    dest.append(src[0..99]) else return 0
    // FIX: the terminator is written, and the scan stops at the end
    dest.push(0) else return 0
    var n: Int in 0..=100 = 0
    while n < dest.len && dest[n] != 0 {
      n = n + 1
    }
    return n''', '99', note='the scan for a terminator must be bounded to be accepted')

plain(126, 'char_declare_loop', R, 'U8', '''
    // FLAW: data is the small buffer
    let data: Array[U8, 50] = filled(65)
    var dest: Array[U8, 100] = filled(67)
    for i in 0..dest.len {
      dest[i] = data[i]
    }
    return dest[99]''', 'U8', '''
    // FIX: data is the large buffer
    let data: Array[U8, 100] = filled(65)
    var dest: Array[U8, 100] = filled(67)
    for i in 0..dest.len {
      dest[i] = data[i]
    }
    return dest[99]''', '65')

plain(126, 'char_declare_memcpy', R, 'Int in 0..=100', '''
    // FLAW: data is the small buffer
    let data: Array[U8, 50] = filled(65)
    var dest: Bytes[max 100] = []
    dest.append(data[0..100]) else return 0
    return dest.len''', 'Int in 0..=100', '''
    // FIX: data is the large buffer
    let data: Array[U8, 100] = filled(65)
    var dest: Bytes[max 100] = []
    dest.append(data[0..100]) else return 0
    return dest.len''', '100')

for v, flawed, fixed, ret, want in [
    ('loop', '''
        for i in 0..100 {
          dest[i] = data_buffer[base + i]
        }
        return dest[0]''', None, 'U8', '65'),
    ('cpy', '''
        var i: Int in 0..=100 = 0
        while i < 100 && data_buffer[base + i] != 0 {
          dest[i] = data_buffer[base + i]
          i = i + 1
        }
        return dest[0]''', None, 'U8', '65'),
]:
    pre = '''
        var data_buffer: Array[U8, 100] = filled(65)
        data_buffer[99] = 0
        var dest: Array[U8, 100] = filled(67)'''
    plain(127, 'char_declare_' + v, R, ret, pre + '''
        // FLAW: data points 8 bytes before the buffer
        let base: Int in -8..=0 = -8''' + flawed, ret, pre + '''
        // FIX: data points at the buffer
        let base: Int in -8..=0 = 0''' + flawed, want, note='a pointer before the buffer is a negative base offset')

for v, n in [('memcpy', 100), ('ncpy', 99)]:
    pre = '''
        let data_buffer: Array[U8, 100] = filled(65)
        var dest: Bytes[max 100] = []'''
    plain(127, 'char_declare_' + v, R, 'Int in 0..=100', pre + '''
        // FLAW: data points 8 bytes before the buffer
        let base: Int in -8..=0 = -8
        dest.append(data_buffer[base..base + %d]) else return 0
        return dest.len''' % n, 'Int in 0..=100', pre + '''
        // FIX: data points at the buffer
        let base: Int in -8..=0 = 0
        dest.append(data_buffer[base..base + %d]) else return 0
        return dest.len''' % n, str(n), note='a pointer before the buffer is a negative base offset')


# ------------------------------------------------- integer overflow

TY = {'char': ('I8', -128, 127), 'short': ('I16', -32768, 32767), 'int': ('I32', -2 ** 31, 2 ** 31 - 1),
      'int64_t': ('I64', -2 ** 63, 2 ** 63 - 1), 'unsigned_int': ('U32', 0, 2 ** 32 - 1)}
SQUARE = {'I8': ('abs(data) < 11', lambda v: abs(v) < 11), 'I16': ('abs(data) < 181', lambda v: abs(v) < 181),
          'I32': ('abs(data) < 46340', lambda v: abs(v) < 46340),
          'I64': ('data >= -3037000499 && data <= 3037000499', lambda v: abs(v) <= 3037000499),
          'U32': ('data <= 65535', lambda v: v <= 65535)}
O = 'Integer overflow or underflow'


def arith(cname, op):
    t, lo, hi = TY[cname]
    opt = t + '?'
    neg = [-3] if lo < 0 else []
    if op in ('add', 'sub'):
        sym, lim, cmp = ('+', hi, '<') if op == 'add' else ('-', lo, '>')
        ok = (lambda v: v < hi) if op == 'add' else (lambda v: v > lo)
        d = 1 if op == 'add' else -1
        return dict(ret_bad=t, bad=body('''
            // FLAW: nothing bounds data before the arithmetic
            let answer: %s = data %s 1
            return answer''' % (t, sym)), ret_good=opt, good=body('''
            // FIX: the arithmetic is done only where it fits
            if data %s %d {
              let answer: %s = data %s 1
              return some(answer)
            }
            return none''' % (cmp, lim, t, sym)),
                    expect=lambda v: some(v + d) if ok(v) else 'none', samples=[5, lim, lim - d] + neg)
    if op == 'multiply':
        # CWE190 multiplies positives, CWE191 negatives.
        raise AssertionError
    if op in ('mul_up', 'mul_down'):
        if op == 'mul_up':
            guard, lim, cmp = 'data > 0', hi // 2, '<'
            ok = lambda v: 0 < v < hi // 2
        else:
            guard, lim, cmp = 'data < 0', -((-lo) // 2), '>'
            ok = lambda v: -((-lo) // 2) < v < 0
        return dict(ret_bad=t, bad=body('''
            if %s {
              // FLAW: nothing bounds data before the arithmetic
              let answer: %s = data * 2
              return answer
            }
            return 0''' % (guard, t)), ret_good=opt, good=body('''
            if %s {
              // FIX: the arithmetic is done only where it fits
              if data %s %d {
                let answer: %s = data * 2
                return some(answer)
              }
            }
            return none''' % (guard, cmp, lim, t)),
                    expect=lambda v: some(v * 2) if ok(v) else 'none',
                    samples=[5, hi, hi // 2, hi // 2 - 1] + ([-5, lo, -((-lo) // 2), -((-lo) // 2) + 1] if lo < 0 else []))
    if op == 'square':
        cond, ok = SQUARE[t]
        return dict(ret_bad=t, bad=body('''
            // FLAW: nothing bounds data before the arithmetic
            let answer: %s = data * data
            return answer''' % t), ret_good=opt, good=body('''
            // FIX: the arithmetic is done only where it fits
            if %s {
              let answer: %s = data * data
              return some(answer)
            }
            return none''' % (cond, t)),
                    expect=lambda v: some(v * v) if ok(v) else 'none', samples=[3, hi, 10] + ([-4, lo] if lo < 0 else []))
    step = {'postinc': 'd += 1', 'preinc': 'd = d + 1', 'postdec': 'd -= 1', 'predec': 'd = d - 1'}[op]
    up = op.endswith('inc')
    lim, cmp, d = (hi, '<', 1) if up else (lo, '>', -1)
    ok = (lambda v: v < hi) if up else (lambda v: v > lo)
    return dict(ret_bad=t, bad=body('''
        var d: %s = data
        // FLAW: nothing bounds data before the arithmetic
        %s
        return d''' % (t, step)), ret_good=opt, good=body('''
        // FIX: the arithmetic is done only where it fits
        if data %s %d {
          var d: %s = data
          %s
          return some(d)
        }
        return none''' % (cmp, lim, t, step)),
                expect=lambda v: some(v + d) if ok(v) else 'none', samples=[5, lim, lim - d] + neg)


def arith_case(cwe, cname, kind, op):
    t, lo, hi = TY[cname]
    lit = {'max': hi, 'min': lo}.get(kind)
    sink_op = op
    if op == 'multiply':
        sink_op = 'mul_up' if cwe == 190 else 'mul_down'
    combine(cwe, '%s_%s_%s' % (cname, kind, op), O, Source(kind, t, lit), arith(cname, sink_op))


for cname, kind, op in [
    ('int', 'fgets', 'add'), ('int', 'fscanf', 'multiply'), ('int', 'rand', 'square'), ('int', 'max', 'postinc'),
    ('int', 'connect_socket', 'preinc'), ('int', 'max', 'add'), ('int', 'fgets', 'multiply'),
    ('int', 'connect_socket', 'square'),
    ('char', 'fscanf', 'add'), ('char', 'max', 'multiply'), ('char', 'rand', 'square'), ('char', 'max', 'postinc'),
    ('char', 'rand', 'preinc'),
    ('short', 'max', 'add'), ('short', 'rand', 'multiply'), ('short', 'fscanf', 'square'),
    ('int64_t', 'max', 'add'), ('int64_t', 'fscanf', 'multiply'), ('int64_t', 'rand', 'square'),
    ('int64_t', 'rand', 'postinc'),
    ('unsigned_int', 'max', 'add'), ('unsigned_int', 'rand', 'multiply'),
]:
    arith_case(190, cname, kind, op)

for cname, kind, op in [
    ('int', 'fgets', 'sub'), ('int', 'fscanf', 'multiply'), ('int', 'min', 'postdec'), ('int', 'rand', 'predec'),
    ('int', 'connect_socket', 'sub'),
    ('char', 'min', 'sub'), ('char', 'rand', 'multiply'), ('char', 'fscanf', 'postdec'),
    ('short', 'fscanf', 'sub'), ('short', 'min', 'multiply'), ('short', 'rand', 'predec'),
    ('int64_t', 'min', 'sub'), ('int64_t', 'rand', 'multiply'), ('int64_t', 'fscanf', 'predec'),
    ('unsigned_int', 'min', 'sub'), ('unsigned_int', 'rand', 'postdec'),
]:
    arith_case(191, cname, kind, op)

for kind, lit in [('fgets', None), ('fixed', 1073741825), ('rand', None)]:
    combine(680, 'malloc_' + kind, O, Source(kind, literal=lit), dict(
        ret_bad='U32', bad=body('''
            // FLAW: data * sizeof(int) is the size asked for, and nothing bounds data
            let size: U32 = data * 4
            return size'''), ret_good='U32?', good=body('''
            // FIX: the count is bounded before it is scaled
            if data < 0 || data > 1073741823 { return none }
            let size: U32 = data * 4
            return some(size)'''),
        expect=lambda v: some(v * 4) if 0 <= v <= 1073741823 else 'none', samples=[20, 1073741825, -1]))


# ------------------------------------------------- conversions

N = 'Bad narrowing or sign conversion'


def trunc(to):
    lo, hi = (-128, 127) if to == 'I8' else (-32768, 32767)
    return dict(ret_bad=to, bad=body('''
        // FLAW: the value is stored in a narrower type as it is
        let narrowed: %s = data
        return narrowed''' % to), ret_good=to + '?', good=body('''
        // FIX: the conversion says what happens when the value does not fit
        let narrowed: %s = narrow(data) else return none
        return some(narrowed)''' % to),
                expect=lambda v: some(v) if lo <= v <= hi else 'none', samples=[100, 300, -129, 70000 if to == 'I16' else 127])


combine(197, 'int_fgets_to_char', N, Source('fgets'), trunc('I8'))
combine(197, 'int_fscanf_to_short', N, Source('fscanf'), trunc('I16'))
combine(197, 'int_large_to_char', N, Source('large', literal=32772), trunc('I8'))
combine(197, 'int_rand_to_short', N, Source('rand'), trunc('I16'))
combine(197, 'int_connect_socket_to_char', N, Source('connect_socket'), trunc('I8'))
combine(197, 'short_fgets', N, Source('fgets', 'I16'), trunc('I8'))
combine(197, 'short_large', N, Source('large', 'I16', 128), trunc('I8'))
combine(197, 'short_rand', N, Source('rand', 'I16'), trunc('I8'))


def as_size_copy():
    return dict(ret_bad='Int in 0..=100', bad=body('''
        let source: Array[U8, 100] = filled(65)
        var dest: Bytes[max 100] = []
        if data < 100 {
          // FLAW: a negative count is taken as a size
          dest.append(source[0..data]) else return 0
        }
        return dest.len'''), ret_good='Int in 0..=100', good=body('''
        let source: Array[U8, 100] = filled(65)
        var dest: Bytes[max 100] = []
        // FIX: the count is checked on both sides
        if data >= 0 && data < 100 {
          dest.append(source[0..data]) else return 0
        }
        return dest.len'''),
                expect=lambda v: str(v) if 0 <= v < 100 else '0', samples=[10, -1, 100, 99])


def as_size_alloc():
    return dict(ret_bad='U32', bad=body('''
        if data < 100 {
          // FLAW: a negative count is taken as a size
          let size: U32 = data
          return size
        }
        return 0'''), ret_good='U32', good=body('''
        // FIX: the count is checked on both sides
        if data > 0 && data < 100 {
          let size: U32 = data
          return size
        }
        return 0'''),
                expect=lambda v: str(v) if 0 < v < 100 else '0', samples=[10, -1, 100, 99])


combine(194, 'fgets_malloc', N, Source('fgets', 'I16'), as_size_alloc())
combine(194, 'fscanf_memcpy', N, Source('fscanf', 'I16'), as_size_copy())
combine(194, 'negative_memcpy', N, Source('negative', 'I16', -1), as_size_copy())
combine(194, 'rand_malloc', N, Source('rand', 'I16'), as_size_alloc())
combine(194, 'connect_socket_memcpy', N, Source('connect_socket', 'I16'), as_size_copy())
combine(195, 'fgets_memcpy', N, Source('fgets'), as_size_copy())
combine(195, 'fscanf_malloc', N, Source('fscanf'), as_size_alloc())
combine(195, 'negative_strncpy', N, Source('negative', literal=-1), as_size_copy())
combine(195, 'rand_memcpy', N, Source('rand'), as_size_copy())
combine(195, 'connect_socket_malloc', N, Source('connect_socket'), as_size_alloc())

add(196, 'basic', N, '''
    fn @_bad(seed: U32) -> I32 {
      let int_unsigned = input.rand_u32(seed)
      // FLAW: an unsigned value above INT_MAX is stored as signed
      let int_signed: I32 = int_unsigned
      return int_signed
    }''', '''
    fn @_good(seed: U32) -> I32? {
      let int_unsigned = input.rand_u32(seed)
      // FIX: the value is checked against INT_MAX first
      if int_unsigned > 2147483647 { return none }
      let int_signed: I32 = int_unsigned
      return some(int_signed)
    }''', '''
    test "@ good" {
%s
    }''' % '\n'.join('      expect @_good(%d) == %s' % (s, some(lcg(s)) if lcg(s) <= 2147483647 else 'none') for s in SEEDS))

FLT_MAX = '340282346638528859811704183484516925440.0'
E50 = '1' + '0' * 50 + '.0'
add(681, 'double2int', N, '''
    fn @_bad(double_number: F64) -> I32 {
      // FLAW: the double is taken as an int whatever its size
      let n: I32 = to_int(double_number)
      return n
    }''', '''
    fn @_good(double_number: F64) -> I32? {
      // FIX: a value that has no int is faced
      let n: I32 = to_int(double_number) else return none
      return some(n)
    }''', '''
    test "@ good" {
      expect @_good(2.5) == some(2)
      expect @_good(%s) == none
    }''' % E50)
add(681, 'doubleNaN2int', N, '''
    fn @_bad(x: F64) -> I32 {
      let double_number = sqrt(x)
      // FLAW: the square root of a negative is a NaN, which has no int
      let n: I32 = to_int(double_number)
      return n
    }''', '''
    fn @_good(x: F64) -> I32? {
      let double_number = sqrt(x)
      // FIX: a value that has no int is faced
      let n: I32 = to_int(double_number) else return none
      return some(n)
    }''', '''
    test "@ good" {
      expect @_good(16.0) == some(4)
      expect @_good(-1.0) == none
    }''')
add(681, 'double2float', N, '''
    fn @_bad(double_number: F64) -> F32 {
      // FLAW: a double above FLT_MAX has no float
      return to_f32(double_number)
    }''', '''
    fn @_good(double_number: F64) -> F32? {
      // FIX: a value that has no float is faced
      let f = to_f32(double_number) else return none
      return some(f)
    }''', '''
    test "@ good" {
      expect @_good(%s) == none
      let f = @_good(2.5) else fail
      expect f == 2.5
    }''' % E50)


# ------------------------------------------------- divide by zero

D = 'Divide by zero'


def div(op):
    sym = '/' if op == 'divide' else '%'

    def want(v):
        if v == 0:
            return 'none'
        q = abs(100) // abs(v)
        r = 100 - q * abs(v)
        return some((q if v > 0 else -q) if op == 'divide' else r)
    return dict(ret_bad='I32', bad=body('''
        // FLAW: data may be zero
        return 100 %s data''' % sym), ret_good='I32?', good=body('''
        // FIX: the divisor is tested first
        if data != 0 {
          return some(100 %s data)
        }
        return none''' % sym), expect=want, samples=[7, 0, -3])


for kind, lit in [('fgets', None), ('fscanf', None), ('rand', None), ('connect_socket', None), ('zero', 0)]:
    for op in ['divide', 'modulo']:
        combine(369, 'int_%s_%s' % (kind, op), D, Source(kind, literal=lit), div(op))

for kind in ['fscanf', 'zero']:
    params = 'data: F32' if kind == 'fscanf' else ''
    setup = '' if kind == 'fscanf' else '\n      let data: F32 = 0.0'
    arg = '0.0' if kind == 'fscanf' else ''
    good_test = ('expect @_good(0.0) == none\n      expect @_good(4.0) == some(25)' if kind == 'fscanf'
                 else 'expect @_good() == none')
    add(369, 'float_' + kind, D, '''
    fn @_bad(%s) -> I32? {%s
      // FLAW: data may be zero. The quotient is then an infinity, not a trap,
      // and the conversion to an int is where that has to be faced.
      let answer: I32 = to_int(100.0 / data) else return none
      return some(answer)
    }''' % (params, setup), '''
    fn @_good(%s) -> I32? {%s
      // FIX: the divisor is tested first
      if abs(data) > 0.000001 {
        let answer: I32 = to_int(100.0 / data) else return none
        return some(answer)
      }
      return none
    }''' % (params, setup), '''
    test "@ bad: the infinity has no int, and the conversion says so" {
      expect @_bad(%s) == none
    }

    test "@ good" {
      %s
    }''' % (arg, good_test), where='run',
        note='float division by zero is defined (IEEE 754); the forced check is on to_int')


# ------------------------------------------------- stale handles

H = 'Stale handle'
KINDS = {
    'char': ('v: U8', '{ v: 65 }', 'U8', '.v', '65'),
    'int': ('v: I32', '{ v: 5 }', 'I32', '.v', '5'),
    'int64_t': ('v: I64', '{ v: 5 }', 'I64', '.v', '5'),
    'struct': ('int_one: I32\n  int_two: I32', '{ int_one: 1, int_two: 2 }', 'I32', '.int_one', '1'),
    'array_char': ('v: Bytes[max 100]', '{ v: [65, 65] }', 'Int in 0..=100', '.v.len', '2'),
    'array_int': ('v: List[I32, max 100]', '{ v: [1, 2, 3] }', 'Int in 0..=100', '.v.len', '3'),
    'array_struct': ('ones: List[I32, max 10]\n  twos: List[I32, max 10]', '{ ones: [1], twos: [2] }',
                     'Int in 0..=10', '.ones.len', '1'),
}


def table(cwe, kind):
    cols = KINDS[kind][0]
    t = 'm%d_%s' % (cwe, kind)
    row = 'M%d' % cwe + ''.join(p.capitalize() for p in kind.split('_'))
    return t, row, 'table %s: %s[max 4] {\n  %s\n}' % (t, row, cols)


for variant, kind in [('malloc_free_char', 'char'), ('malloc_free_int', 'int'), ('malloc_free_int64_t', 'int64_t'),
                      ('malloc_free_struct', 'struct'), ('new_delete_array_char', 'array_char'),
                      ('new_delete_array_int', 'array_int')]:
    t, row, decl = table(415, kind)
    init = KINDS[kind][1]
    reuse = ''
    if kind == 'char':
        reuse = '''
    test "a stale ID cannot free the row that took its slot" {
      let first = %(t)s.insert(%(row)s %(init)s) else fail
      %(t)s.drop(first)
      let second = %(t)s.insert(%(row)s %(init)s) else fail
      %(t)s.drop(first)
      expect %(t)s.len == 1
      let _ = %(t)s.get(second) else fail
    }
''' % locals()
    add(415, variant, H, '''
    fn @_bad() -> Int in 0..=4
      writes %(t)s
    {
      let data = %(t)s.insert(%(row)s %(init)s) else return 4
      %(t)s.drop(data)
      // FLAW: freed a second time. The ID is stale, so nothing is there to free.
      %(t)s.drop(data)
      return %(t)s.len
    }''' % locals(), '''
    fn @_good() -> Int in 0..=4
      writes %(t)s
    {
      let data = %(t)s.insert(%(row)s %(init)s) else return 4
      // FIX: freed once
      %(t)s.drop(data)
      return %(t)s.len
    }''' % locals(), '''
    test "@ bad: accepted; the second drop does nothing" {
      expect @_bad() == 0
    }
''' + reuse + '''
    test "@ good" {
      expect @_good() == 0
    }''', where='run', decl=[decl],
        note='ACCEPTED and harmless: free is drop, which has no failure; a second drop of a stale ID does nothing')

for variant, kind in [('malloc_free_char', 'char'), ('malloc_free_int', 'int'), ('malloc_free_int64_t', 'int64_t'),
                      ('malloc_free_struct', 'struct'), ('new_delete_array_char', 'array_char'),
                      ('new_delete_array_struct', 'array_struct')]:
    t, row, decl = table(416, kind)
    cols, init, ret, read, want = KINDS[kind]
    add(416, variant, H, '''
    fn @_bad() -> %(ret)s
      writes %(t)s
    {
      let data = %(t)s.insert(%(row)s %(init)s) else return 0
      %(t)s.drop(data)
      // FLAW: used after it was freed
      return %(t)s.at(data)%(read)s
    }''' % locals(), '''
    fn @_good() -> %(ret)s
      writes %(t)s
    {
      let data = %(t)s.insert(%(row)s %(init)s) else return 0
      // FIX: used before it is freed
      let seen = %(t)s.at(data)%(read)s
      %(t)s.drop(data)
      return seen
    }''' % locals(), '''
    test "@ good" {
      expect @_good() == %(want)s
    }''' % locals(), decl=[decl])

add(416, 'return_freed_ptr', H, '''
    fn @_bad() -> Int in 0..=16
      writes reversed
    {
      let id = @_helper_bad() else return 0
      // FLAW: the helper freed what it returned
      return reversed.at(id).text.len
    }

    fn @_helper_bad() -> ReversedId?
      writes reversed
    {
      let id = reversed.insert(Reversed { text: "kniSdaB" }) else return none
      reversed.drop(id)
      return some(id)
    }''', '''
    fn @_good() -> Int in 0..=16
      writes reversed
    {
      let id = @_helper_good() else return 0
      // FIX: the helper keeps the row, and the read faces a stale ID anyway
      let row = reversed.get(id) else return 0
      return row.text.len
    }

    fn @_helper_good() -> ReversedId?
      writes reversed
    {
      return reversed.insert(Reversed { text: "kniSdooG" })
    }''', '''
    test "@ good" {
      expect @_good() == 8
    }''', decl=['table reversed: Reversed[max 4] {\n  text: Text[max 16]\n}'])


# ------------------------------------------------- uninitialised values

U = 'Uninitialised value'
for variant, ty, init, want in [('int', 'I32', '5', '5'), ('int64_t', 'I64', '5', '5'), ('double', 'F64', '5.0', '5.0')]:
    add(457, variant, U, '''
    fn @_bad() -> %s {
      // FLAW: no value is given
      var data: %s
      return data
    }''' % (ty, ty), '''
    fn @_good() -> %s {
      // FIX: initialised
      var data: %s = %s
      return data
    }''' % (ty, ty, init), '''
    test "@ good" {
      expect @_good() == %s
    }''' % want)

add(457, 'struct', U, '''
    fn @_bad() -> I64 {
      // FLAW: no value is given
      var data: input.TwoInts
      return data.int_one + data.int_two
    }''', '''
    fn @_good() -> I64 {
      // FIX: initialised
      var data = input.TwoInts { int_one: 1, int_two: 2 }
      return data.int_one + data.int_two
    }''', '''
    test "@ good" {
      expect @_good() == 3
    }''')

add(457, 'char_pointer', U, '''
    fn @_bad() -> Int in 0..=16 {
      // FLAW: no value is given
      var data: Text[max 16]
      return data.len
    }''', '''
    fn @_good() -> Int in 0..=16 {
      // FIX: initialised
      var data: Text[max 16] = "string"
      return data.len
    }''', '''
    test "@ good" {
      expect @_good() == 6
    }''')

for elem, ty, zero, val, want in [('int', 'I32', '0', 'i', '9'), ('double', 'F64', '0.0', 'to_f64(i)', '9.0')]:
    add(457, '%s_array_declare_no_init' % elem, U, '''
    fn @_bad() -> %(ty)s {
      // FLAW: the array is never given its elements
      var data: Array[%(ty)s, 10]
      return data[9]
    }''' % locals(), '''
    fn @_good() -> %(ty)s {
      // FIX: every element is set
      var data: Array[%(ty)s, 10] = filled(%(zero)s)
      for i in 0..10 {
        data[i] = %(val)s
      }
      return data[9]
    }''' % locals(), '''
    test "@ good" {
      expect @_good() == %(want)s
    }''' % locals())
    add(457, '%s_array_declare_partial_init' % elem, U, '''
    fn @_bad() -> %(ty)s {
      var data: Array[%(ty)s, 10]
      // FLAW: only the first half is set
      for i in 0..5 {
        data[i] = %(val)s
      }
      return data[9]
    }''' % locals(), '''
    fn @_good() -> %(ty)s {
      // FIX: every element is set
      var data: Array[%(ty)s, 10] = filled(%(zero)s)
      for i in 0..10 {
        data[i] = %(val)s
      }
      return data[9]
    }''' % locals(), '''
    test "@ good" {
      expect @_good() == %(want)s
    }''' % locals(), note='an array has no half-initialised state: it is given whole')

add(457, 'struct_array_declare_partial_init', U, '''
    fn @_bad() -> I32 {
      var data: Array[input.TwoInts, 10]
      // FLAW: only the first half is set
      for i in 0..5 {
        data[i] = input.TwoInts { int_one: i, int_two: i }
      }
      return data[9].int_one
    }''', '''
    fn @_good() -> I32 {
      // FIX: every element is set
      var data: Array[input.TwoInts, 10] = filled(input.TwoInts { int_one: 0, int_two: 0 })
      for i in 0..10 {
        data[i] = input.TwoInts { int_one: i, int_two: i }
      }
      return data[9].int_one
    }''', '''
    test "@ good" {
      expect @_good() == 9
    }''', note='an array has no half-initialised state: it is given whole')

for variant, op_bad, op_good in [('char_cat', 'data.append(source) else return 0', 'data.append(source) else return 0'),
                                 ('char_ncat', 'data.append(source) else return 0', 'data.append(source) else return 0')]:
    add(665, variant, U, '''
    fn @_bad() -> Int in 0..=100 {
      // FLAW: the text appended to was never given a value
      var data: Text[max 100]
      let source: Text[max 100] = "%s"
      %s
      return data.len
    }''' % (C99, op_bad), '''
    fn @_good() -> Int in 0..=100 {
      // FIX: the text starts empty
      var data: Text[max 100] = ""
      let source: Text[max 100] = "%s"
      %s
      return data.len
    }''' % (C99, op_good), '''
    test "@ good" {
      expect @_good() == 99
    }''')


# ------------------------------------------------- unchecked errors

E = 'Unchecked error or missing value'

IO = {
    'fgets': ('writes stdio.console', 'let data = stdio.fgets()', 'return data.len', 'let _ = stdio.fgets()',
              ['expect @_good() == "Eof"', 'stdio.feed("hello")', 'expect @_good() == "done"']),
    'fputs': ('writes stdio.console', 'stdio.fputs("string")', 'return 6', 'stdio.fputs("string")',
              ['expect @_good() == "done"']),
    'fread': ('writes stdio.files', 'let data = stdio.fread(file)', 'return data.len', 'let _ = stdio.fread(file)',
              ['expect @_good() == "done"']),
    'fwrite': ('writes stdio.files', 'stdio.fwrite(file, s: "string")', 'return 6', 'stdio.fwrite(file, s: "string")',
               ['expect @_good() == "done"']),
    'remove': ('writes stdio.files', 'stdio.remove("removemebad.txt")', 'return 1', 'stdio.remove("removemebad.txt")',
               ['expect @_good() == "NotFound"']),
    'rename': ('writes stdio.files', 'stdio.rename("oldbadfilename.txt", to: "newbadfilename.txt")', 'return 1',
               'stdio.rename("oldbadfilename.txt", to: "newbadfilename.txt")', ['expect @_good() == "NotFound"']),
    'sscanf': ('', 'let n = stdio.sscanf_int("x")', 'return 1', 'let _ = stdio.sscanf_int("x")',
               ['expect @_good() == "NoDigits"']),
}


def io_good(v):
    clause, bad_op, ret, good_op, checks = IO[v]
    head = '  let file = stdio.create("file.txt") else return "no file"\n    ' if v in ('fread', 'fwrite') else '  '
    cl = ('\n      ' + clause + '\n    {') if clause else ' {'
    good = '''
    fn @_good() -> Text[max 128]%s
    %s// FIX: the failure is looked at, and reported by name
      %s else |e| return describe(e)
      return "done"
    }''' % (cl, head, good_op)
    test = '''
    test "@ good" {
      %s
    }''' % '\n      '.join(checks)
    return good, test


for v in ['fgets', 'fputs', 'fread', 'fwrite', 'remove', 'rename']:
    clause, bad_op, ret, good_op, checks = IO[v]
    head_bad = '  let file = stdio.create("file.txt") else return 0\n    ' if v in ('fread', 'fwrite') else '  '
    good, test = io_good(v)
    add(252, 'char_' + v, E, '''
    fn @_bad() -> Int in 0..=100
      %s
    {
    %s// FLAW: the call can fail, and its result is not looked at
      %s
      %s
    }''' % (clause, head_bad, bad_op, ret), good, test)

for v, cond in [
    ('fgets', 'stdio.fgets() == ""'),
    ('fputs', 'stdio.fputs("string") == 0'),
    ('rename', 'stdio.rename("oldbadfilename.txt", to: "newbadfilename.txt") == 0'),
    ('sscanf', 'stdio.sscanf_int("x") == 0'),
]:
    clause = IO[v][0]
    cl = ('\n      ' + clause + '\n    {') if clause else ' {'
    good, test = io_good(v)
    add(253, 'char_' + v, E, '''
    fn @_bad() -> Int in 0..=1%s
      // FLAW: the result is compared with a value that does not mean failure
      if %s { return 0 }
      return 1
    }''' % (cl, cond), good, test, note='a failure is not a value: there is no sentinel to compare with')

add(390, 'fopen', E, '''
    fn @_bad() -> Int in 0..=100
      reads stdio.files
    {
      // FLAW: the missing file is noticed and nothing is done about it
      let file = stdio.fopen("file.txt") else return 0
      let data = stdio.fread(file) else ""
      return data.len
    }''', '''
    fn @_good() -> Int in 0..=100 or stdio.IoError
      reads stdio.files
    {
      // FIX: the failure is reported to the caller
      let file = stdio.fopen("file.txt") else fail NotFound
      let data = stdio.fread(file)?
      return data.len
    }''', '''
    test "@ good" {
      let _ = @_good() else |e| {
        expect e == NotFound
        return
      }
      fail
    }''', note='a failure cannot be replaced by a value without being looked at')

add(390, 'fgets_char', E, '''
    fn @_bad() -> Int in 0..=100
      writes stdio.console
    {
      // FLAW: the failure is noticed and nothing is done about it
      let data = stdio.fgets() else ""
      return data.len
    }''', '''
    fn @_good() -> Int in 0..=100 or stdio.IoError
      writes stdio.console
    {
      // FIX: the failure is reported to the caller
      let data = stdio.fgets()?
      return data.len
    }''', '''
    test "@ good" {
      let _ = @_good() else |e| {
        expect e == Eof
        return
      }
      fail
    }''', note='a failure cannot be replaced by a value without being looked at')

add(391, 'strtol', E, '''
    fn @_bad() -> I32 {
      // FLAW: the number does not fit, and the failure is not looked at
      let long_number = stdio.strtol("68719476735")
      return long_number
    }''', '''
    fn @_good() -> I32 or stdio.IoError {
      // FIX: the failure is reported to the caller
      let long_number = stdio.strtol("68719476735")?
      return long_number
    }''', '''
    test "@ good" {
      let _ = @_good() else |e| {
        expect e == Range
        return
      }
      fail
    }''', note='0xfffffffff written in base 10')

for variant, ty, val, ret, read in [('char', 'U8', '65', 'U8', 'data'), ('int', 'I32', '5', 'I32', 'data'),
                                    ('int64_t', 'I64', '5', 'I64', 'data'),
                                    ('struct', 'input.TwoInts', 'input.TwoInts { int_one: 1, int_two: 2 }', 'I32',
                                     'data.int_one')]:
    use_bad = 'return data' if read == 'data' else 'return ' + read
    use_good = 'return v' if read == 'data' else 'return v.int_one'
    add(476, variant, E, '''
    fn @_bad() -> %(ret)s {
      let data: %(ty)s? = none
      // FLAW: there may be nothing there
      %(use_bad)s
    }''' % locals(), '''
    fn @_good() -> %(ret)s {
      let data: %(ty)s? = none
      // FIX: the missing case is faced
      let v = data else return 0
      %(use_good)s
    }''' % locals(), '''
    test "@ good" {
      expect @_good() == 0
    }''', note='a pointer that may be NULL is an optional')

add(476, 'binary_if', E, '''
    fn @_bad() -> Int in 0..=1 {
      let two_ints: input.TwoInts? = none
      // FLAW: both sides are evaluated, so the field is read with nothing there
      if two_ints != none && two_ints.int_one == 5 { return 1 }
      return 0
    }''', '''
    fn @_good() -> Int in 0..=1 {
      let two_ints: input.TwoInts? = none
      // FIX: the field is read only from a value that is there
      if two_ints is some(v) {
        if v.int_one == 5 { return 1 }
      }
      return 0
    }''', '''
    test "@ good" {
      expect @_good() == 0
    }''', note='a pointer that may be NULL is an optional')

add(476, 'deref_after_check', E, '''
    fn @_bad() -> I32 {
      let int_pointer: I32? = none
      // FLAW: tested for nothing, then read all the same
      if int_pointer == none {
        return int_pointer + 0
      }
      return 0
    }''', '''
    fn @_good() -> I32 {
      let int_pointer: I32? = none
      // FIX: read only where there is a value
      if int_pointer is some(v) {
        return v
      }
      return 0
    }''', '''
    test "@ good" {
      expect @_good() == 0
    }''', note='a pointer that may be NULL is an optional')

for variant, kind in [('char_malloc', 'char'), ('int_malloc', 'int'), ('int64_t_calloc', 'int64_t'),
                      ('struct_calloc', 'struct')]:
    t, row, decl = table(690, kind)
    cols, init, ret, read, want = KINDS[kind]
    add(690, variant, E, '''
    fn @_bad() -> %(ret)s
      writes %(t)s
    {
      // FLAW: the allocation may have failed
      let data = %(t)s.insert(%(row)s %(init)s)
      return %(t)s.at(data)%(read)s
    }''' % locals(), '''
    fn @_good() -> %(ret)s
      writes %(t)s
    {
      // FIX: the failed allocation is faced
      let data = %(t)s.insert(%(row)s %(init)s) else return 0
      return %(t)s.at(data)%(read)s
    }''' % locals(), '''
    test "@ good" {
      expect @_good() == %(want)s
    }''' % locals(), decl=[decl], note='malloc as an insert into a table: none when it is full')

add(690, 'fopen', E, '''
    fn @_bad() -> Int in 0..=100 or stdio.IoError
      reads stdio.files
    {
      // FLAW: the file may not have opened
      let file = stdio.fopen("file.txt")
      let data = stdio.fread(file) else fail NotFound
      return data.len
    }''', '''
    fn @_good() -> Int in 0..=100 or stdio.IoError
      reads stdio.files
    {
      // FIX: the missing file is faced, and reported to the caller
      let file = stdio.fopen("file.txt") else fail NotFound
      let data = stdio.fread(file)?
      return data.len
    }''', '''
    test "@ good" {
      let _ = @_good() else |e| {
        expect e == NotFound
        return
      }
      fail
    }''')


# ------------------------------------------------- capacity, recursion, contracts

C = 'Capacity or resource limit'
ALLOC = '''fn alloc_chars(size: Int in 0..=100) -> Bytes[max 100] {
  var chars: Bytes[max 100] = []
  for i in 0..size {
    chars.push(65) else break
  }
  return chars
}'''
for kind in ['fgets', 'fscanf', 'rand', 'connect_socket']:
    combine(789, 'malloc_char_' + kind, C, Source(kind), dict(
        ret_bad='Int in 0..=100', bad=body('''
            if data > 5 {
              // FLAW: no upper limit on the size asked for
              let my_string = alloc_chars(data)
              return my_string.len
            }
            return 0'''), ret_good='Int in 0..=100', good=body('''
            // FIX: the size has an upper limit
            if data > 5 && data < 100 {
              let my_string = alloc_chars(data)
              return my_string.len
            }
            return 0'''),
        expect=lambda v: str(v) if 5 < v < 100 else '0', samples=[20, 2147483647, 3, -1]),
        decl=[ALLOC], note='an allocation is a buffer with a capacity fixed in its type')

for variant, kind in [('fgets_for_loop', 'fgets'), ('rand_fwrite', 'rand')]:
    src = Source(kind)
    r1 = RAND['I32'](1)
    add(400, variant, C, fn('bad', src.params, 'U32', src.setup + body('''
        var printed: U32 = 0
        // FLAW: nothing bounds the count
        for i in 0..data {
          printed = saturating_add(printed, 1)
        }
        return printed''')), fn('good', src.params, 'U32', src.setup + body('''
        var printed: U32 = 0
        // FIX: the count is validated first
        if data > 0 && data <= 20 {
          for i in 0..data {
            printed = saturating_add(printed, 1)
          }
        }
        return printed''')), '''
    test "@ good" {
      expect @_good(%s) == %s
      expect @_good(%s) == %s
    }''' % (('"7"', '7', '"2000000000"', '0') if kind == 'fgets' else
            ('1', str(r1) if 0 < r1 <= 20 else '0', '2', str(RAND['I32'](2)) if 0 < RAND['I32'](2) <= 20 else '0')),
        note='rejected under the opt-in manifest key loop_max = 1000; without it a loop count is not bounded')

DEPTH = 'error DepthError { TooDeep }'
add(674, 'infinite_recursive_call', C, '''
    fn @_bad() -> U32 {
      // FLAW: calls itself with no end
      return @_bad()
    }''', '''
    fn @_good() -> U32 or DepthError
      recurses max 16 else TooDeep
    {
      // FIX: the depth is declared, and going past it is a failure
      let below = @_good()?
      return below
    }''', '''
    test "@ good" {
      let _ = @_good() else |e| {
        expect e == TooDeep
        return
      }
      fail
    }''', decl=[DEPTH], note='the healthy form is a declared depth; Juliet simply removes the call')

add(674, 'unbounded_recursive_call', C, '''
    fn @_bad() -> U32 {
      return @_helper_bad(4294967295)
    }

    fn @_helper_bad(level: U32) -> U32 {
      if level == 0 { return 0 }
      // FLAW: as deep as level, which is UINT_MAX
      return @_helper_bad(level - 1)
    }''', '''
    fn @_good() -> U32 or DepthError {
      return @_helper_good(10)
    }

    fn @_helper_good(level: U32) -> U32 or DepthError
      recurses max 16 else TooDeep
    {
      if level == 0 { return 0 }
      // FIX: the depth is declared, and going past it is a failure
      let below = @_helper_good(level - 1)?
      return below
    }''', '''
    test "@ good" {
      let r = @_good() else fail
      expect r == 0
      let _ = @_helper_good(4294967295) else |e| {
        expect e == TooDeep
        return
      }
      fail
    }''', decl=[DEPTH])

ASSERT = '''fn assert_above(data: I32) -> I32
  requires data > 5
{
  return data
}'''
for kind, lit in [('fgets', None), ('fscanf', None), ('rand', None), ('fixed', 4)]:
    combine(617, kind, C, Source(kind, literal=lit), dict(
        ret_bad='I32', bad=body('''
            // FLAW: the assertion can be reached with data <= 5
            return assert_above(data)'''), ret_good='I32?', good=body('''
            // FIX: the assertion is reached only where it holds
            if data > 5 {
              return some(assert_above(data))
            }
            return none'''),
        expect=lambda v: some(v) if v > 5 else 'none', samples=[10, 5, -1]),
        decl=[ASSERT], note='assert as a requires clause, proven at the call')

add(478, 'basic', C, '''
    fn @_bad(seed: U32) -> U8 {
      let x: Int in 0..=2 = input.rand_u32(seed) % 3
      // FLAW: x can be 2, and no arm takes it
      return match x {
        0 -> 48
        1 -> 49
      }
    }''', '''
    fn @_good(seed: U32) -> U8 {
      let x: Int in 0..=2 = input.rand_u32(seed) % 3
      // FIX: every value has an arm
      return match x {
        0 -> 48
        1 -> 49
        _ -> 50
      }
    }''', '''
    test "@ good" {
%s
    }''' % '\n'.join('      expect @_good(%d) == %d' % (s, 48 + lcg(s) % 3) for s in SEEDS))


# ---------------------------------------------------------------- output

assert len(CASES) == 200, len(CASES)
assert len({c['name'] for c in CASES}) == 200

ORDER = ['use', 'const', 'type', 'error', 'table', 'state', 'fn']


def surface(fn):
    """Splits a function into its .api.blz declaration (signature and clauses)
    and its .blz text (signature and body). A case is public: the program a
    run project builds is a library of the good versions, which its tests
    call; a private function only tests call is unused (C032)."""
    lines = fn.split('\n')
    j = 0
    while not lines[j].rstrip().endswith('{'):
        j += 1
    head = lines[:j + 1]
    if head[-1].strip() == '{':
        head = head[:-1]
    else:
        head[-1] = head[-1].rstrip()[:-1].rstrip()
    return '\n'.join(head), '\n'.join([head[0] + ' {'] + lines[j + 1:])


def write_project(root, name, kind, keys=''):
    src = os.path.join(root, 'src')
    os.makedirs(src, exist_ok=True)
    for f in glob.glob(os.path.join(src, '*')):
        os.remove(f)
    with open(os.path.join(root, 'project.toml'), 'w') as f:
        f.write('name       = "%s"\nkind       = "lib"\nstack_max  = 262144\n%s[dependencies]\n' % (name, keys))
    for mod, blzi, blz in [('input', helpers.INPUT_BLZI, helpers.INPUT_BLZ), ('stdio', helpers.STDIO_BLZI, helpers.STDIO_BLZ)]:
        open(os.path.join(src, mod + '.api.blz'), 'w').write(blzi)
        open(os.path.join(src, mod + '.blz'), 'w').write(blz)
    # Group by CWE, then split so no file passes the 500-line limit.
    by_cwe = {}
    for c in CASES:
        if c['proj'] == name:
            by_cwe.setdefault(c['cwe'], []).append(c)
    for cwe, cs in sorted(by_cwe.items()):
        chunks, cur, n = [], [], 0
        for c in cs:
            size = 0
            if kind == 'run':
                size = c['good'].count('\n') + c['test'].count('\n') + 8
                if c['where'] == 'run':
                    size += c['bad'].count('\n') + 3
            elif c['where'] == 'unproven':
                size = c['bad'].count('\n') + 4
            if cur and n + size > 380:
                chunks.append(cur)
                cur, n = [], 0
            cur.append(c)
            n += size
        chunks.append(cur)
        for k, chunk in enumerate(chunks):
            mod = 'cwe%d' % cwe + ('' if len(chunks) == 1 else '_' + 'abcdefgh'[k])
            fns, tests, decls, public = [], [], [], []
            for c in chunk:
                c[kind + '_module'] = mod
                trace = '// Juliet: %s' % c['file']
                parts = []
                if kind == 'unproven' and c['where'] == 'unproven':
                    parts.append(c['bad'])
                if kind == 'run':
                    if c['where'] == 'run':
                        parts.append(c['bad'])
                    parts.append(c['good'])
                    tests.append(c['test'].replace('@', c['name']))
                for p in parts:
                    p = p.replace('@', c['name'])
                    if kind == 'run':
                        sig, p = surface(p)
                        public.append('/' + trace + '\n' + sig)
                    fns.append(trace + '\n' + p)
                if parts:
                    for d in c['decl']:
                        if d not in decls:
                            decls.append(d)
            if not fns:
                continue
            def head(text):
                uses = ['use ' + u for u in ('input', 'stdio') if u + '.' in text]
                return '\n'.join(uses) + ('\n\n' if uses else '')
            decls.sort(key=lambda d: ORDER.index(d.split()[0]))
            code = '\n\n'.join(decls + fns)
            open(os.path.join(src, mod + '.blz'), 'w').write(head(code) + code + '\n')
            surf = '\n\n'.join(public)
            open(os.path.join(src, mod + '.api.blz'), 'w').write(head(surf) + surf + ('\n' if surf else ''))
            if tests:
                text = '\n\n'.join(tests)
                open(os.path.join(src, mod + '.test.blz'), 'w').write(head(text) + text + '\n')


# loop_max is the opt-in key that rejects the CWE-400 cases; it holds for
# every other loop here.
KEYS = 'loop_max   = 1000\n'
write_project(os.path.join(REPO, 'testdata', 'unproven', 'juliet'), 'juliet', 'unproven', KEYS)
write_project(os.path.join(REPO, 'testdata', 'run', 'juliet'), 'juliet', 'run', KEYS)

import json  # noqa: E402
json.dump([{k: c[k] for k in c if k not in ('bad', 'good', 'test', 'decl')} for c in CASES],
          open(os.path.join(os.path.dirname(__file__), 'cases.json'), 'w'), indent=1)
print(len(CASES), 'cases')
