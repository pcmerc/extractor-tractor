// How to play a chord on a guitar, a ukulele or a piano. Pure functions; the tests in
// internal/web/jstest check the notes of every shape.

// The notes of each kind of chord, in semitones above its root.
export const intervals = {
  maj: [0, 4, 7], min: [0, 3, 7], 7: [0, 4, 7, 10], min7: [0, 3, 7, 10], maj7: [0, 4, 7, 11],
  5: [0, 7], 6: [0, 4, 7, 9], min6: [0, 3, 7, 9], 9: [0, 4, 7, 10, 14], add9: [0, 4, 7, 14], sus2: [0, 2, 7], sus4: [0, 5, 7],
  dim: [0, 3, 6], dim7: [0, 3, 6, 9], min7b5: [0, 3, 6, 10], aug: [0, 4, 8],
};

// The open strings, as MIDI notes.
export const strings = { guitar: [40, 45, 50, 55, 59, 64], ukulele: [67, 60, 64, 69] };
export const instruments = { guitar: "Guitar", ukulele: "Ukulele", piano: "Piano" };

// Shapes are written as "frets/fingers", from the lowest string of a guitar, or the
// first of a ukulele, to the last. x is not played, 0 is an open string, and fingers
// go from 1, the index finger, to 4. A finger on several strings lies flat.

// Guitar shapes with open strings, by root.
const open = {
  maj: { 0: "x32010/x32010", 2: "xx0232/xx0132", 4: "022100/023100", 7: "320003/210003", 9: "x02220/x01230" },
  min: { 2: "xx0231/xx0231", 4: "022000/023000", 9: "x02210/x02310" },
  7: { 0: "x32310/x32410", 2: "xx0212/xx0213", 4: "020100/020100", 7: "320001/320001", 9: "x02020/x02030", 11: "x21202/x21304" },
  min7: { 2: "xx0211/xx0211", 4: "020000/020000", 9: "x02010/x02010", 11: "x20202/x10203" },
  maj7: { 0: "x32000/x32000", 2: "xx0222/xx0111", 4: "021100/031200", 5: "xx3210/xx3210", 7: "320002/310002", 9: "x02120/x02130" },
  5: { 2: "xx023x/xx013x", 4: "022xxx/012xxx", 9: "x022xx/x012xx" },
  6: { 0: "x32210/x42310", 2: "xx0202/xx0102", 4: "022120/023140", 7: "320000/210000", 9: "x02222/x01111" },
  min6: { 2: "xx0201/xx0201", 4: "022020/012030", 9: "x02212/x02314" },
  9: { 4: "020102/020103", 7: "300201/300201", 9: "x02423/x01312" },
  add9: { 0: "x32030/x21030", 4: "024100/024100", 5: "xx3213/xx3214", 7: "300203/200103", 9: "x02420/x01320" },
  sus2: { 0: "x30013/x30014", 2: "xx0230/xx0130", 4: "024400/013400", 5: "xx3013/xx3014", 7: "300033/200034", 9: "x02200/x01200" },
  sus4: { 0: "x33011/x34011", 2: "xx0233/xx0134", 4: "022200/023400", 7: "330013/230014", 9: "x02230/x01240" },
  dim: { 2: "xx0131/xx0132", 9: "x0121x/x0132x" },
  dim7: { 2: "xx0101/xx0102", 9: "x01212/x01324" },
  min7b5: { 2: "xx0111/xx0111", 4: "010033/010034", 9: "x0101x/x0102x" },
  aug: { 0: "x32110/x32110", 2: "xx0332/xx0231", 4: "032110/032110", 7: "321003/321004", 9: "x03221/x04231" },
};

// Guitar shapes without open strings, which can be moved along the neck. The first
// string that is played has the root.
const movable = {
  maj: ["133211/134211", "x13331/x12341"],
  min: ["133111/134111", "x13321/x13421"],
  7: ["131211/131211", "x13131/x13141"],
  min7: ["131111/131111", "x13121/x13121"],
  maj7: ["1x221x/1x342x", "x13231/x13241"],
  5: ["133xxx/134xxx", "x133xx/x134xx"],
  6: ["2x132x/2x143x", "x13333/x13333"],
  min6: ["2x122x/2x134x", "x2x132/x2x143"],
  9: ["131213/131214", "x21222/x21333"],
  add9: ["x4314x/x3214x"],
  sus2: ["x13311/x13411", "xx1341/xx1341"],
  sus4: ["133311/123411", "x13341/x12341"],
  dim: ["x1232x/x1243x", "xx1242/xx1243"],
  dim7: ["2x121x/2x131x", "x2313x/x2314x", "xx1212/xx1324"],
  min7b5: ["2x221x/2x341x", "x1212x/x1324x", "xx1222/xx1234"],
  aug: ["1x322x/1x423x", "x3211x/x3211x", "xx1443/xx1342"],
};

// Ukulele shapes from C to B. Its strings don't go from low to high, so other notes than
// the root can be the lowest. That is why some chords share their shapes.
const ukulele = {
  maj: "0003/0003 1114/1114 2220/1230 0331/0341 4442/2341 2010/2010 3121/3121 0232/0132 5343/3121 2100/2100 3211/3211 4322/3211",
  min: "0333/0123 1104/1203 2210/2310 3321/3421 0432/0321 1013/1024 2120/2130 0231/0231 1342/1342 2000/2000 3111/3111 4222/3111",
  7: "0001/0001 1112/1112 2223/1112 3334/1112 1202/1203 2310/2310 3424/2314 0212/0213 1323/1324 0100/0100 1211/1211 2322/1211",
  min7: "3333/1111 1102/1203 2213/2314 3324/2314 0202/0102 1313/1314 2424/1314 0211/0211 1322/1423 0000/0000 1111/1111 2222/1111",
  maj7: "0002/0002 1113/1113 2224/1113 3335/1113 1302/1302 2413/2413 3524/2413 0222/0111 1333/1234 1100/1200 3210/3210 4321/4321",
  sus4: "0013/0013 1124/1124 0230/0120 1341/1341 4400/2300 3011/3012 4122/4123 0233/0123 1344/1234 2200/1200 3311/3411 4422/3411",
  min7b5: "3323/2314 0102/0102 1213/1214 2324/1214 0201/0201 1312/1312 2423/1312 0111/0111 1222/1234 2333/1234 1101/1203 2212/2314",
  dim: "5323/4213 0104/0104 7545/4213 2320/1320 0401/0401 4542/2431 2020/1020 0131/0132 1242/1243 2353/1243 3101/3102 4212/4213",
  dim7: "2323/1324 0101/0102 1212/1324",
  aug: "1003/1003 2110/2110 3221/4231 0332/0231",
  add9: "0203/0203 1314/1314 2425/1314 0311/0311 1422/1423 0010/0010 1121/1121 2232/1121 3343/1121 2102/2103 3213/3214 4324/3214",
  5: "0033/0012 1144/1134 2250/1240 33x1/23x1 4402/3401 x013/x013 x124/x124 023x/012x 134x/134x 2400/1300 3x11/3x11 4x22/3x11",
};
const HIGHEST = 10; // fret where a shape for the guitar may start, if there is another one

// Kinds with the notes of another chord, except perhaps the root: [kind, semitones above].
const shared = { 6: ["min7", 9], min6: ["min7b5", 9], sus2: ["sus4", 7], 9: ["min7b5", 4] };

const read = (text) => {
  const [frets, fingers] = text.split("/").map((part) => [...part].map((one) => (one === "x" ? null : Number(one))));
  return { frets, fingers };
};
const wrap = (note) => ((note % 12) + 12) % 12;
const moved = (shape, by) => ({ ...shape, frets: shape.frets.map((fret) => fret === null ? null : fret + by) });
const lowest = ({ frets }) => Math.min(...frets.filter((fret) => fret));

// All shapes for a chord {root, kind} on "guitar" or "ukulele", the usual one first:
// {frets, fingers}, each with one entry per string, or null for a string that is not
// played. Empty when nobody plays.
export function shapes(instrument, { root, kind }) {
  if (!Object.hasOwn(intervals, kind)) return [];
  if (instrument === "ukulele") {
    const [as, up] = shared[kind] ?? [kind, 0];
    const all = ukulele[as].split(" ");
    return [read(all[wrap(root + up) % all.length])];
  }
  const easy = open[kind][root] ? [read(open[kind][root])] : [];
  const others = movable[kind].map((text) => {
    const shape = read(text);
    const first = shape.frets.findIndex((fret) => fret !== null);
    return moved(shape, wrap(root - strings.guitar[first] - shape.frets[first]));
  });
  others.sort((a, b) => lowest(a) - lowest(b));
  return [...easy, ...others.filter((shape, i) => lowest(shape) <= HIGHEST || (!i && !easy.length))];
}

// The keys of a chord on a piano, counted in semitones from the C below its root.
export const keysOf = ({ root, kind }) => (intervals[kind] ?? []).map((interval) => root + interval);

// The part of the neck to draw: the first of `count` frets. 1 when the nut is visible.
export function firstFret({ frets }, count) {
  return Math.max(...frets) <= count ? 1 : lowest({ frets });
}

// Fingers that lie flat across several strings: {finger, fret, from, to}, as indexes of strings.
export function barres({ frets, fingers }) {
  return [1, 2, 3, 4].flatMap((finger) => {
    const on = fingers.flatMap((one, i) => (one === finger ? [i] : []));
    return on.length > 1 ? [{ finger, fret: frets[on[0]], from: on[0], to: on.at(-1) }] : [];
  });
}

// The shape in words, from the first string to the last.
export const spoken = ({ frets }) => frets.map((fret) => (fret === null ? "not played" : fret ? `fret ${fret}` : "open")).join(", ");
