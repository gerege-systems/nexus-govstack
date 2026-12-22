/*
 * e-ID Mongolia — «e-ID-ээр нэвтрэх» widget. One script for any relying party.
 *
 *   <script src="/eid-login.js"></script>
 *   <div data-eid-login data-api="https://your.site/api" data-next="/home"></div>
 *
 * or EIDLogin.mount(element, { api, lang, onStart, onSuccess, onError }).
 *
 * The button opens a dialog that draws the QR code with its verification code
 * at once (redrawn every second for a v3 device link), counts down, and offers
 * a registration number instead; on a phone it hands the session to the e-ID
 * app. It holds no secret: every call goes to YOUR backend (with its cookies),
 * which holds the relying party's secret and talks to e-ID —
 *   POST {api}/auth/eid/start     { callbackUrl }            → { session_id, device_link_url, device_link?, verification_code, expires_at, qr_refresh? }
 *   POST {api}/auth/eid/start-id  { national_id, callbackUrl } → same
 *   POST {api}/auth/eid/poll      { session_id }             → { state: RUNNING | COMPLETE | EXPIRED | REFUSED }
 *   POST {api}/auth/eid/qr        { session_id }             → { device_link_url }   (v3 QR frame)
 * Paths are options (startPath, startIdPath, pollPath, qrPath, mePath).
 *
 * The button and dialog are e-ID Mongolia's alone: its wordmark
 * (eid-wordmark.svg beside this script), never the page's brand.
 *
 * Theme with CSS variables: --eid-btn-h (the button's height), --eid-accent, --eid-fg, --eid-muted, --eid-surface,
 * --eid-surface-2, --eid-border, --eid-hover, --eid-tint, --eid-radius, and each
 * with -dark for the dark dialog (options.theme, or a "dark" class on <html>).
 *
 * Bundles qrcodegen (Project Nayuki, MIT) for the QR code; no other dependency.
 */
(function () {
  "use strict";
  if (window.EIDLogin) return;


  // src/third-party/qrcodegen/index.ts
  /**
   * @license QR Code generator library (TypeScript)
   * Copyright (c) Project Nayuki.
   * SPDX-License-Identifier: MIT
   */
  var qrcodegen;
  ((qrcodegen2) => {
    const _QrCode = class _QrCode {
      /*-- Constructor (low level) and fields --*/
      // Creates a new QR Code with the given version number,
      // error correction level, data codeword bytes, and mask number.
      // This is a low-level API that most users should not use directly.
      // A mid-level API is the encodeSegments() function.
      constructor(version, errorCorrectionLevel, dataCodewords, msk) {
        this.version = version;
        this.errorCorrectionLevel = errorCorrectionLevel;
        // The modules of this QR Code (false = light, true = dark).
        // Immutable after constructor finishes. Accessed through getModule().
        this.modules = [];
        // Indicates function modules that are not subjected to masking. Discarded when constructor finishes.
        this.isFunction = [];
        if (version < _QrCode.MIN_VERSION || version > _QrCode.MAX_VERSION)
          throw new RangeError("Version value out of range");
        if (msk < -1 || msk > 7)
          throw new RangeError("Mask value out of range");
        this.size = version * 4 + 17;
        let row = [];
        for (let i = 0; i < this.size; i++)
          row.push(false);
        for (let i = 0; i < this.size; i++) {
          this.modules.push(row.slice());
          this.isFunction.push(row.slice());
        }
        this.drawFunctionPatterns();
        const allCodewords = this.addEccAndInterleave(dataCodewords);
        this.drawCodewords(allCodewords);
        if (msk == -1) {
          let minPenalty = 1e9;
          for (let i = 0; i < 8; i++) {
            this.applyMask(i);
            this.drawFormatBits(i);
            const penalty = this.getPenaltyScore();
            if (penalty < minPenalty) {
              msk = i;
              minPenalty = penalty;
            }
            this.applyMask(i);
          }
        }
        assert(0 <= msk && msk <= 7);
        this.mask = msk;
        this.applyMask(msk);
        this.drawFormatBits(msk);
        this.isFunction = [];
      }
      /*-- Static factory functions (high level) --*/
      // Returns a QR Code representing the given Unicode text string at the given error correction level.
      // As a conservative upper bound, this function is guaranteed to succeed for strings that have 738 or fewer
      // Unicode code points (not UTF-16 code units) if the low error correction level is used. The smallest possible
      // QR Code version is automatically chosen for the output. The ECC level of the result may be higher than the
      // ecl argument if it can be done without increasing the version.
      static encodeText(text, ecl) {
        const segs = qrcodegen2.QrSegment.makeSegments(text);
        return _QrCode.encodeSegments(segs, ecl);
      }
      // Returns a QR Code representing the given binary data at the given error correction level.
      // This function always encodes using the binary segment mode, not any text mode. The maximum number of
      // bytes allowed is 2953. The smallest possible QR Code version is automatically chosen for the output.
      // The ECC level of the result may be higher than the ecl argument if it can be done without increasing the version.
      static encodeBinary(data, ecl) {
        const seg = qrcodegen2.QrSegment.makeBytes(data);
        return _QrCode.encodeSegments([seg], ecl);
      }
      /*-- Static factory functions (mid level) --*/
      // Returns a QR Code representing the given segments with the given encoding parameters.
      // The smallest possible QR Code version within the given range is automatically
      // chosen for the output. Iff boostEcl is true, then the ECC level of the result
      // may be higher than the ecl argument if it can be done without increasing the
      // version. The mask number is either between 0 to 7 (inclusive) to force that
      // mask, or -1 to automatically choose an appropriate mask (which may be slow).
      // This function allows the user to create a custom sequence of segments that switches
      // between modes (such as alphanumeric and byte) to encode text in less space.
      // This is a mid-level API; the high-level API is encodeText() and encodeBinary().
      static encodeSegments(segs, ecl, minVersion = 1, maxVersion = 40, mask = -1, boostEcl = true) {
        if (!(_QrCode.MIN_VERSION <= minVersion && minVersion <= maxVersion && maxVersion <= _QrCode.MAX_VERSION) || mask < -1 || mask > 7)
          throw new RangeError("Invalid value");
        let version;
        let dataUsedBits;
        for (version = minVersion; ; version++) {
          const dataCapacityBits2 = _QrCode.getNumDataCodewords(version, ecl) * 8;
          const usedBits = QrSegment.getTotalBits(segs, version);
          if (usedBits <= dataCapacityBits2) {
            dataUsedBits = usedBits;
            break;
          }
          if (version >= maxVersion)
            throw new RangeError("Data too long");
        }
        for (const newEcl of [_QrCode.Ecc.MEDIUM, _QrCode.Ecc.QUARTILE, _QrCode.Ecc.HIGH]) {
          if (boostEcl && dataUsedBits <= _QrCode.getNumDataCodewords(version, newEcl) * 8)
            ecl = newEcl;
        }
        let bb = [];
        for (const seg of segs) {
          appendBits(seg.mode.modeBits, 4, bb);
          appendBits(seg.numChars, seg.mode.numCharCountBits(version), bb);
          for (const b of seg.getData())
            bb.push(b);
        }
        assert(bb.length == dataUsedBits);
        const dataCapacityBits = _QrCode.getNumDataCodewords(version, ecl) * 8;
        assert(bb.length <= dataCapacityBits);
        appendBits(0, Math.min(4, dataCapacityBits - bb.length), bb);
        appendBits(0, (8 - bb.length % 8) % 8, bb);
        assert(bb.length % 8 == 0);
        for (let padByte = 236; bb.length < dataCapacityBits; padByte ^= 236 ^ 17)
          appendBits(padByte, 8, bb);
        let dataCodewords = [];
        while (dataCodewords.length * 8 < bb.length)
          dataCodewords.push(0);
        bb.forEach((b, i) => dataCodewords[i >>> 3] |= b << 7 - (i & 7));
        return new _QrCode(version, ecl, dataCodewords, mask);
      }
      /*-- Accessor methods --*/
      // Returns the color of the module (pixel) at the given coordinates, which is false
      // for light or true for dark. The top left corner has the coordinates (x=0, y=0).
      // If the given coordinates are out of bounds, then false (light) is returned.
      getModule(x, y) {
        return 0 <= x && x < this.size && 0 <= y && y < this.size && this.modules[y][x];
      }
      // Modified to expose modules for easy access
      getModules() {
        return this.modules;
      }
      /*-- Private helper methods for constructor: Drawing function modules --*/
      // Reads this object's version field, and draws and marks all function modules.
      drawFunctionPatterns() {
        for (let i = 0; i < this.size; i++) {
          this.setFunctionModule(6, i, i % 2 == 0);
          this.setFunctionModule(i, 6, i % 2 == 0);
        }
        this.drawFinderPattern(3, 3);
        this.drawFinderPattern(this.size - 4, 3);
        this.drawFinderPattern(3, this.size - 4);
        const alignPatPos = this.getAlignmentPatternPositions();
        const numAlign = alignPatPos.length;
        for (let i = 0; i < numAlign; i++) {
          for (let j = 0; j < numAlign; j++) {
            if (!(i == 0 && j == 0 || i == 0 && j == numAlign - 1 || i == numAlign - 1 && j == 0))
              this.drawAlignmentPattern(alignPatPos[i], alignPatPos[j]);
          }
        }
        this.drawFormatBits(0);
        this.drawVersion();
      }
      // Draws two copies of the format bits (with its own error correction code)
      // based on the given mask and this object's error correction level field.
      drawFormatBits(mask) {
        const data = this.errorCorrectionLevel.formatBits << 3 | mask;
        let rem = data;
        for (let i = 0; i < 10; i++)
          rem = rem << 1 ^ (rem >>> 9) * 1335;
        const bits = (data << 10 | rem) ^ 21522;
        assert(bits >>> 15 == 0);
        for (let i = 0; i <= 5; i++)
          this.setFunctionModule(8, i, getBit(bits, i));
        this.setFunctionModule(8, 7, getBit(bits, 6));
        this.setFunctionModule(8, 8, getBit(bits, 7));
        this.setFunctionModule(7, 8, getBit(bits, 8));
        for (let i = 9; i < 15; i++)
          this.setFunctionModule(14 - i, 8, getBit(bits, i));
        for (let i = 0; i < 8; i++)
          this.setFunctionModule(this.size - 1 - i, 8, getBit(bits, i));
        for (let i = 8; i < 15; i++)
          this.setFunctionModule(8, this.size - 15 + i, getBit(bits, i));
        this.setFunctionModule(8, this.size - 8, true);
      }
      // Draws two copies of the version bits (with its own error correction code),
      // based on this object's version field, iff 7 <= version <= 40.
      drawVersion() {
        if (this.version < 7)
          return;
        let rem = this.version;
        for (let i = 0; i < 12; i++)
          rem = rem << 1 ^ (rem >>> 11) * 7973;
        const bits = this.version << 12 | rem;
        assert(bits >>> 18 == 0);
        for (let i = 0; i < 18; i++) {
          const color = getBit(bits, i);
          const a = this.size - 11 + i % 3;
          const b = Math.floor(i / 3);
          this.setFunctionModule(a, b, color);
          this.setFunctionModule(b, a, color);
        }
      }
      // Draws a 9*9 finder pattern including the border separator,
      // with the center module at (x, y). Modules can be out of bounds.
      drawFinderPattern(x, y) {
        for (let dy = -4; dy <= 4; dy++) {
          for (let dx = -4; dx <= 4; dx++) {
            const dist = Math.max(Math.abs(dx), Math.abs(dy));
            const xx = x + dx;
            const yy = y + dy;
            if (0 <= xx && xx < this.size && 0 <= yy && yy < this.size)
              this.setFunctionModule(xx, yy, dist != 2 && dist != 4);
          }
        }
      }
      // Draws a 5*5 alignment pattern, with the center module
      // at (x, y). All modules must be in bounds.
      drawAlignmentPattern(x, y) {
        for (let dy = -2; dy <= 2; dy++) {
          for (let dx = -2; dx <= 2; dx++)
            this.setFunctionModule(x + dx, y + dy, Math.max(Math.abs(dx), Math.abs(dy)) != 1);
        }
      }
      // Sets the color of a module and marks it as a function module.
      // Only used by the constructor. Coordinates must be in bounds.
      setFunctionModule(x, y, isDark) {
        this.modules[y][x] = isDark;
        this.isFunction[y][x] = true;
      }
      /*-- Private helper methods for constructor: Codewords and masking --*/
      // Returns a new byte string representing the given data with the appropriate error correction
      // codewords appended to it, based on this object's version and error correction level.
      addEccAndInterleave(data) {
        const ver = this.version;
        const ecl = this.errorCorrectionLevel;
        if (data.length != _QrCode.getNumDataCodewords(ver, ecl))
          throw new RangeError("Invalid argument");
        const numBlocks = _QrCode.NUM_ERROR_CORRECTION_BLOCKS[ecl.ordinal][ver];
        const blockEccLen = _QrCode.ECC_CODEWORDS_PER_BLOCK[ecl.ordinal][ver];
        const rawCodewords = Math.floor(_QrCode.getNumRawDataModules(ver) / 8);
        const numShortBlocks = numBlocks - rawCodewords % numBlocks;
        const shortBlockLen = Math.floor(rawCodewords / numBlocks);
        let blocks = [];
        const rsDiv = _QrCode.reedSolomonComputeDivisor(blockEccLen);
        for (let i = 0, k = 0; i < numBlocks; i++) {
          let dat = data.slice(k, k + shortBlockLen - blockEccLen + (i < numShortBlocks ? 0 : 1));
          k += dat.length;
          const ecc = _QrCode.reedSolomonComputeRemainder(dat, rsDiv);
          if (i < numShortBlocks)
            dat.push(0);
          blocks.push(dat.concat(ecc));
        }
        let result = [];
        for (let i = 0; i < blocks[0].length; i++) {
          blocks.forEach((block, j) => {
            if (i != shortBlockLen - blockEccLen || j >= numShortBlocks)
              result.push(block[i]);
          });
        }
        assert(result.length == rawCodewords);
        return result;
      }
      // Draws the given sequence of 8-bit codewords (data and error correction) onto the entire
      // data area of this QR Code. Function modules need to be marked off before this is called.
      drawCodewords(data) {
        if (data.length != Math.floor(_QrCode.getNumRawDataModules(this.version) / 8))
          throw new RangeError("Invalid argument");
        let i = 0;
        for (let right = this.size - 1; right >= 1; right -= 2) {
          if (right == 6)
            right = 5;
          for (let vert = 0; vert < this.size; vert++) {
            for (let j = 0; j < 2; j++) {
              const x = right - j;
              const upward = (right + 1 & 2) == 0;
              const y = upward ? this.size - 1 - vert : vert;
              if (!this.isFunction[y][x] && i < data.length * 8) {
                this.modules[y][x] = getBit(data[i >>> 3], 7 - (i & 7));
                i++;
              }
            }
          }
        }
        assert(i == data.length * 8);
      }
      // XORs the codeword modules in this QR Code with the given mask pattern.
      // The function modules must be marked and the codeword bits must be drawn
      // before masking. Due to the arithmetic of XOR, calling applyMask() with
      // the same mask value a second time will undo the mask. A final well-formed
      // QR Code needs exactly one (not zero, two, etc.) mask applied.
      applyMask(mask) {
        if (mask < 0 || mask > 7)
          throw new RangeError("Mask value out of range");
        for (let y = 0; y < this.size; y++) {
          for (let x = 0; x < this.size; x++) {
            let invert;
            switch (mask) {
              case 0:
                invert = (x + y) % 2 == 0;
                break;
              case 1:
                invert = y % 2 == 0;
                break;
              case 2:
                invert = x % 3 == 0;
                break;
              case 3:
                invert = (x + y) % 3 == 0;
                break;
              case 4:
                invert = (Math.floor(x / 3) + Math.floor(y / 2)) % 2 == 0;
                break;
              case 5:
                invert = x * y % 2 + x * y % 3 == 0;
                break;
              case 6:
                invert = (x * y % 2 + x * y % 3) % 2 == 0;
                break;
              case 7:
                invert = ((x + y) % 2 + x * y % 3) % 2 == 0;
                break;
              default:
                throw new Error("Unreachable");
            }
            if (!this.isFunction[y][x] && invert)
              this.modules[y][x] = !this.modules[y][x];
          }
        }
      }
      // Calculates and returns the penalty score based on state of this QR Code's current modules.
      // This is used by the automatic mask choice algorithm to find the mask pattern that yields the lowest score.
      getPenaltyScore() {
        let result = 0;
        for (let y = 0; y < this.size; y++) {
          let runColor = false;
          let runX = 0;
          let runHistory = [0, 0, 0, 0, 0, 0, 0];
          for (let x = 0; x < this.size; x++) {
            if (this.modules[y][x] == runColor) {
              runX++;
              if (runX == 5)
                result += _QrCode.PENALTY_N1;
              else if (runX > 5)
                result++;
            } else {
              this.finderPenaltyAddHistory(runX, runHistory);
              if (!runColor)
                result += this.finderPenaltyCountPatterns(runHistory) * _QrCode.PENALTY_N3;
              runColor = this.modules[y][x];
              runX = 1;
            }
          }
          result += this.finderPenaltyTerminateAndCount(runColor, runX, runHistory) * _QrCode.PENALTY_N3;
        }
        for (let x = 0; x < this.size; x++) {
          let runColor = false;
          let runY = 0;
          let runHistory = [0, 0, 0, 0, 0, 0, 0];
          for (let y = 0; y < this.size; y++) {
            if (this.modules[y][x] == runColor) {
              runY++;
              if (runY == 5)
                result += _QrCode.PENALTY_N1;
              else if (runY > 5)
                result++;
            } else {
              this.finderPenaltyAddHistory(runY, runHistory);
              if (!runColor)
                result += this.finderPenaltyCountPatterns(runHistory) * _QrCode.PENALTY_N3;
              runColor = this.modules[y][x];
              runY = 1;
            }
          }
          result += this.finderPenaltyTerminateAndCount(runColor, runY, runHistory) * _QrCode.PENALTY_N3;
        }
        for (let y = 0; y < this.size - 1; y++) {
          for (let x = 0; x < this.size - 1; x++) {
            const color = this.modules[y][x];
            if (color == this.modules[y][x + 1] && color == this.modules[y + 1][x] && color == this.modules[y + 1][x + 1])
              result += _QrCode.PENALTY_N2;
          }
        }
        let dark = 0;
        for (const row of this.modules)
          dark = row.reduce((sum, color) => sum + (color ? 1 : 0), dark);
        const total = this.size * this.size;
        const k = Math.ceil(Math.abs(dark * 20 - total * 10) / total) - 1;
        assert(0 <= k && k <= 9);
        result += k * _QrCode.PENALTY_N4;
        assert(0 <= result && result <= 2568888);
        return result;
      }
      /*-- Private helper functions --*/
      // Returns an ascending list of positions of alignment patterns for this version number.
      // Each position is in the range [0,177), and are used on both the x and y axes.
      // This could be implemented as lookup table of 40 variable-length lists of integers.
      getAlignmentPatternPositions() {
        if (this.version == 1)
          return [];
        else {
          const numAlign = Math.floor(this.version / 7) + 2;
          const step = this.version == 32 ? 26 : Math.ceil((this.version * 4 + 4) / (numAlign * 2 - 2)) * 2;
          let result = [6];
          for (let pos = this.size - 7; result.length < numAlign; pos -= step)
            result.splice(1, 0, pos);
          return result;
        }
      }
      // Returns the number of data bits that can be stored in a QR Code of the given version number, after
      // all function modules are excluded. This includes remainder bits, so it might not be a multiple of 8.
      // The result is in the range [208, 29648]. This could be implemented as a 40-entry lookup table.
      static getNumRawDataModules(ver) {
        if (ver < _QrCode.MIN_VERSION || ver > _QrCode.MAX_VERSION)
          throw new RangeError("Version number out of range");
        let result = (16 * ver + 128) * ver + 64;
        if (ver >= 2) {
          const numAlign = Math.floor(ver / 7) + 2;
          result -= (25 * numAlign - 10) * numAlign - 55;
          if (ver >= 7)
            result -= 36;
        }
        assert(208 <= result && result <= 29648);
        return result;
      }
      // Returns the number of 8-bit data (i.e. not error correction) codewords contained in any
      // QR Code of the given version number and error correction level, with remainder bits discarded.
      // This stateless pure function could be implemented as a (40*4)-cell lookup table.
      static getNumDataCodewords(ver, ecl) {
        return Math.floor(_QrCode.getNumRawDataModules(ver) / 8) - _QrCode.ECC_CODEWORDS_PER_BLOCK[ecl.ordinal][ver] * _QrCode.NUM_ERROR_CORRECTION_BLOCKS[ecl.ordinal][ver];
      }
      // Returns a Reed-Solomon ECC generator polynomial for the given degree. This could be
      // implemented as a lookup table over all possible parameter values, instead of as an algorithm.
      static reedSolomonComputeDivisor(degree) {
        if (degree < 1 || degree > 255)
          throw new RangeError("Degree out of range");
        let result = [];
        for (let i = 0; i < degree - 1; i++)
          result.push(0);
        result.push(1);
        let root = 1;
        for (let i = 0; i < degree; i++) {
          for (let j = 0; j < result.length; j++) {
            result[j] = _QrCode.reedSolomonMultiply(result[j], root);
            if (j + 1 < result.length)
              result[j] ^= result[j + 1];
          }
          root = _QrCode.reedSolomonMultiply(root, 2);
        }
        return result;
      }
      // Returns the Reed-Solomon error correction codeword for the given data and divisor polynomials.
      static reedSolomonComputeRemainder(data, divisor) {
        let result = divisor.map((_) => 0);
        for (const b of data) {
          const factor = b ^ result.shift();
          result.push(0);
          divisor.forEach((coef, i) => result[i] ^= _QrCode.reedSolomonMultiply(coef, factor));
        }
        return result;
      }
      // Returns the product of the two given field elements modulo GF(2^8/0x11D). The arguments and result
      // are unsigned 8-bit integers. This could be implemented as a lookup table of 256*256 entries of uint8.
      static reedSolomonMultiply(x, y) {
        if (x >>> 8 != 0 || y >>> 8 != 0)
          throw new RangeError("Byte out of range");
        let z = 0;
        for (let i = 7; i >= 0; i--) {
          z = z << 1 ^ (z >>> 7) * 285;
          z ^= (y >>> i & 1) * x;
        }
        assert(z >>> 8 == 0);
        return z;
      }
      // Can only be called immediately after a light run is added, and
      // returns either 0, 1, or 2. A helper function for getPenaltyScore().
      finderPenaltyCountPatterns(runHistory) {
        const n = runHistory[1];
        assert(n <= this.size * 3);
        const core = n > 0 && runHistory[2] == n && runHistory[3] == n * 3 && runHistory[4] == n && runHistory[5] == n;
        return (core && runHistory[0] >= n * 4 && runHistory[6] >= n ? 1 : 0) + (core && runHistory[6] >= n * 4 && runHistory[0] >= n ? 1 : 0);
      }
      // Must be called at the end of a line (row or column) of modules. A helper function for getPenaltyScore().
      finderPenaltyTerminateAndCount(currentRunColor, currentRunLength, runHistory) {
        if (currentRunColor) {
          this.finderPenaltyAddHistory(currentRunLength, runHistory);
          currentRunLength = 0;
        }
        currentRunLength += this.size;
        this.finderPenaltyAddHistory(currentRunLength, runHistory);
        return this.finderPenaltyCountPatterns(runHistory);
      }
      // Pushes the given value to the front and drops the last value. A helper function for getPenaltyScore().
      finderPenaltyAddHistory(currentRunLength, runHistory) {
        if (runHistory[0] == 0)
          currentRunLength += this.size;
        runHistory.pop();
        runHistory.unshift(currentRunLength);
      }
    };
    /*-- Constants and tables --*/
    // The minimum version number supported in the QR Code Model 2 standard.
    _QrCode.MIN_VERSION = 1;
    // The maximum version number supported in the QR Code Model 2 standard.
    _QrCode.MAX_VERSION = 40;
    // For use in getPenaltyScore(), when evaluating which mask is best.
    _QrCode.PENALTY_N1 = 3;
    _QrCode.PENALTY_N2 = 3;
    _QrCode.PENALTY_N3 = 40;
    _QrCode.PENALTY_N4 = 10;
    _QrCode.ECC_CODEWORDS_PER_BLOCK = [
      // Version: (note that index 0 is for padding, and is set to an illegal value)
      //0,  1,  2,  3,  4,  5,  6,  7,  8,  9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40    Error correction level
      [-1, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28, 28, 28, 30, 30, 26, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30],
      // Low
      [-1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28],
      // Medium
      [-1, 13, 22, 18, 26, 18, 24, 18, 22, 20, 24, 28, 26, 24, 20, 30, 24, 28, 28, 26, 30, 28, 30, 30, 30, 30, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30],
      // Quartile
      [-1, 17, 28, 22, 16, 22, 28, 26, 26, 24, 28, 24, 28, 22, 24, 24, 30, 28, 28, 26, 28, 30, 24, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30]
      // High
    ];
    _QrCode.NUM_ERROR_CORRECTION_BLOCKS = [
      // Version: (note that index 0 is for padding, and is set to an illegal value)
      //0, 1, 2, 3, 4, 5, 6, 7, 8, 9,10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40    Error correction level
      [-1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8, 8, 9, 9, 10, 12, 12, 12, 13, 14, 15, 16, 17, 18, 19, 19, 20, 21, 22, 24, 25],
      // Low
      [-1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49],
      // Medium
      [-1, 1, 1, 2, 2, 4, 4, 6, 6, 8, 8, 8, 10, 12, 16, 12, 17, 16, 18, 21, 20, 23, 23, 25, 27, 29, 34, 34, 35, 38, 40, 43, 45, 48, 51, 53, 56, 59, 62, 65, 68],
      // Quartile
      [-1, 1, 1, 2, 4, 4, 4, 5, 6, 8, 8, 11, 11, 16, 16, 18, 16, 19, 21, 25, 25, 25, 34, 30, 32, 35, 37, 40, 42, 45, 48, 51, 54, 57, 60, 63, 66, 70, 74, 77, 81]
      // High
    ];
    let QrCode = _QrCode;
    qrcodegen2.QrCode = _QrCode;
    function appendBits(val, len, bb) {
      if (len < 0 || len > 31 || val >>> len != 0)
        throw new RangeError("Value out of range");
      for (let i = len - 1; i >= 0; i--)
        bb.push(val >>> i & 1);
    }
    function getBit(x, i) {
      return (x >>> i & 1) != 0;
    }
    function assert(cond) {
      if (!cond)
        throw new Error("Assertion error");
    }
    const _QrSegment = class _QrSegment {
      /*-- Constructor (low level) and fields --*/
      // Creates a new QR Code segment with the given attributes and data.
      // The character count (numChars) must agree with the mode and the bit buffer length,
      // but the constraint isn't checked. The given bit buffer is cloned and stored.
      constructor(mode, numChars, bitData) {
        this.mode = mode;
        this.numChars = numChars;
        this.bitData = bitData;
        if (numChars < 0)
          throw new RangeError("Invalid argument");
        this.bitData = bitData.slice();
      }
      /*-- Static factory functions (mid level) --*/
      // Returns a segment representing the given binary data encoded in
      // byte mode. All input byte arrays are acceptable. Any text string
      // can be converted to UTF-8 bytes and encoded as a byte mode segment.
      static makeBytes(data) {
        let bb = [];
        for (const b of data)
          appendBits(b, 8, bb);
        return new _QrSegment(_QrSegment.Mode.BYTE, data.length, bb);
      }
      // Returns a segment representing the given string of decimal digits encoded in numeric mode.
      static makeNumeric(digits) {
        if (!_QrSegment.isNumeric(digits))
          throw new RangeError("String contains non-numeric characters");
        let bb = [];
        for (let i = 0; i < digits.length; ) {
          const n = Math.min(digits.length - i, 3);
          appendBits(parseInt(digits.substring(i, i + n), 10), n * 3 + 1, bb);
          i += n;
        }
        return new _QrSegment(_QrSegment.Mode.NUMERIC, digits.length, bb);
      }
      // Returns a segment representing the given text string encoded in alphanumeric mode.
      // The characters allowed are: 0 to 9, A to Z (uppercase only), space,
      // dollar, percent, asterisk, plus, hyphen, period, slash, colon.
      static makeAlphanumeric(text) {
        if (!_QrSegment.isAlphanumeric(text))
          throw new RangeError("String contains unencodable characters in alphanumeric mode");
        let bb = [];
        let i;
        for (i = 0; i + 2 <= text.length; i += 2) {
          let temp = _QrSegment.ALPHANUMERIC_CHARSET.indexOf(text.charAt(i)) * 45;
          temp += _QrSegment.ALPHANUMERIC_CHARSET.indexOf(text.charAt(i + 1));
          appendBits(temp, 11, bb);
        }
        if (i < text.length)
          appendBits(_QrSegment.ALPHANUMERIC_CHARSET.indexOf(text.charAt(i)), 6, bb);
        return new _QrSegment(_QrSegment.Mode.ALPHANUMERIC, text.length, bb);
      }
      // Returns a new mutable list of zero or more segments to represent the given Unicode text string.
      // The result may use various segment modes and switch modes to optimize the length of the bit stream.
      static makeSegments(text) {
        if (text == "")
          return [];
        else if (_QrSegment.isNumeric(text))
          return [_QrSegment.makeNumeric(text)];
        else if (_QrSegment.isAlphanumeric(text))
          return [_QrSegment.makeAlphanumeric(text)];
        else
          return [_QrSegment.makeBytes(_QrSegment.toUtf8ByteArray(text))];
      }
      // Returns a segment representing an Extended Channel Interpretation
      // (ECI) designator with the given assignment value.
      static makeEci(assignVal) {
        let bb = [];
        if (assignVal < 0)
          throw new RangeError("ECI assignment value out of range");
        else if (assignVal < 1 << 7)
          appendBits(assignVal, 8, bb);
        else if (assignVal < 1 << 14) {
          appendBits(2, 2, bb);
          appendBits(assignVal, 14, bb);
        } else if (assignVal < 1e6) {
          appendBits(6, 3, bb);
          appendBits(assignVal, 21, bb);
        } else
          throw new RangeError("ECI assignment value out of range");
        return new _QrSegment(_QrSegment.Mode.ECI, 0, bb);
      }
      // Tests whether the given string can be encoded as a segment in numeric mode.
      // A string is encodable iff each character is in the range 0 to 9.
      static isNumeric(text) {
        return _QrSegment.NUMERIC_REGEX.test(text);
      }
      // Tests whether the given string can be encoded as a segment in alphanumeric mode.
      // A string is encodable iff each character is in the following set: 0 to 9, A to Z
      // (uppercase only), space, dollar, percent, asterisk, plus, hyphen, period, slash, colon.
      static isAlphanumeric(text) {
        return _QrSegment.ALPHANUMERIC_REGEX.test(text);
      }
      /*-- Methods --*/
      // Returns a new copy of the data bits of this segment.
      getData() {
        return this.bitData.slice();
      }
      // (Package-private) Calculates and returns the number of bits needed to encode the given segments at
      // the given version. The result is infinity if a segment has too many characters to fit its length field.
      static getTotalBits(segs, version) {
        let result = 0;
        for (const seg of segs) {
          const ccbits = seg.mode.numCharCountBits(version);
          if (seg.numChars >= 1 << ccbits)
            return Infinity;
          result += 4 + ccbits + seg.bitData.length;
        }
        return result;
      }
      // Returns a new array of bytes representing the given string encoded in UTF-8.
      static toUtf8ByteArray(str) {
        str = encodeURI(str);
        let result = [];
        for (let i = 0; i < str.length; i++) {
          if (str.charAt(i) != "%")
            result.push(str.charCodeAt(i));
          else {
            result.push(parseInt(str.substring(i + 1, i + 3), 16));
            i += 2;
          }
        }
        return result;
      }
    };
    /*-- Constants --*/
    // Describes precisely all strings that are encodable in numeric mode.
    _QrSegment.NUMERIC_REGEX = /^[0-9]*$/;
    // Describes precisely all strings that are encodable in alphanumeric mode.
    _QrSegment.ALPHANUMERIC_REGEX = /^[A-Z0-9 $%*+.\/:-]*$/;
    // The set of all legal characters in alphanumeric mode,
    // where each character value maps to the index in the string.
    _QrSegment.ALPHANUMERIC_CHARSET = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:";
    let QrSegment = _QrSegment;
    qrcodegen2.QrSegment = _QrSegment;
  })(qrcodegen || (qrcodegen = {}));
  ((qrcodegen2) => {
    let QrCode;
    ((QrCode2) => {
      const _Ecc = class _Ecc {
        // The QR Code can tolerate about 30% erroneous codewords
        /*-- Constructor and fields --*/
        constructor(ordinal, formatBits) {
          this.ordinal = ordinal;
          this.formatBits = formatBits;
        }
      };
      /*-- Constants --*/
      _Ecc.LOW = new _Ecc(0, 1);
      // The QR Code can tolerate about  7% erroneous codewords
      _Ecc.MEDIUM = new _Ecc(1, 0);
      // The QR Code can tolerate about 15% erroneous codewords
      _Ecc.QUARTILE = new _Ecc(2, 3);
      // The QR Code can tolerate about 25% erroneous codewords
      _Ecc.HIGH = new _Ecc(3, 2);
      let Ecc = _Ecc;
      QrCode2.Ecc = _Ecc;
    })(QrCode = qrcodegen2.QrCode || (qrcodegen2.QrCode = {}));
  })(qrcodegen || (qrcodegen = {}));
  ((qrcodegen2) => {
    let QrSegment;
    ((QrSegment2) => {
      const _Mode = class _Mode {
        /*-- Constructor and fields --*/
        constructor(modeBits, numBitsCharCount) {
          this.modeBits = modeBits;
          this.numBitsCharCount = numBitsCharCount;
        }
        /*-- Method --*/
        // (Package-private) Returns the bit width of the character count field for a segment in
        // this mode in a QR Code at the given version number. The result is in the range [0, 16].
        numCharCountBits(ver) {
          return this.numBitsCharCount[Math.floor((ver + 7) / 17)];
        }
      };
      /*-- Constants --*/
      _Mode.NUMERIC = new _Mode(1, [10, 12, 14]);
      _Mode.ALPHANUMERIC = new _Mode(2, [9, 11, 13]);
      _Mode.BYTE = new _Mode(4, [8, 16, 16]);
      _Mode.KANJI = new _Mode(8, [8, 10, 12]);
      _Mode.ECI = new _Mode(7, [0, 0, 0]);
      let Mode = _Mode;
      QrSegment2.Mode = _Mode;
    })(QrSegment = qrcodegen2.QrSegment || (qrcodegen2.QrSegment = {}));
  })(qrcodegen || (qrcodegen = {}));


  // ── e-ID sign-in widget ──────────────────────────────────────────────────

  var TEXT = {
    mn: {
      button: "Нэвтрэх", title: "e-ID Mongolia-аар нэвтрэх", close: "Хаах",
      starting: "Хүсэлт үүсгэж байна…",
      qrSteps: ["e-ID Mongolia апп-аар QR уншуулна", "Код ижил эсэхийг шалгана", "PIN1 оруулж «Зөвшөөрөх» дарна"],
      pushSteps: ["Утсан дээрх мэдэгдлийг нээнэ", "Код ижил эсэхийг шалгана", "PIN1 оруулж «Зөвшөөрөх» дарна"],
      sent: "Апп руу хүсэлт илгээлээ", openApp: "e-ID Mongolia апп-аар нээх",
      openAppHint: "e-ID Mongolia апп-аа нээгээд хүсэлтийг зөвшөөрнө үү.",
      code: "Баталгаажуулах код", confirm: ["Апп дээрх код ижил биш бол ", "татгалзана", " уу."],
      devLogin: "Dev нэвтрэх",
      valid: "Хүчинтэй", expiredShort: "Хугацаа дууссан",
      expiredTitle: "Хүсэлтийн хугацаа дууссан", newQR: "Шинэ QR",
      regTitle: "Регистрийн дугаараар нэвтрэх", regFormat: "2 үсэг, 8 тоо",
      sentHint: "e-ID Mongolia апп-аа нээж, кодыг шалгаад PIN1-ээ оруулна уу.",
      or: "эсвэл", useReg: "Регистрийн дугаараар", useQR: "QR кодоор нэвтрэх",
      reg: "Регистрийн дугаар", regPlaceholder: "АА12345678", regHint: "Таны утсан дээрх e-ID Mongolia апп руу баталгаажуулах хүсэлт очно.",
      send: "Апп руу хүсэлт илгээх",
      expired: "Хүсэлтийн хугацаа дууслаа.", refused: "Хүсэлтийг татгалзлаа.",
      error: "Нэвтрэлт дуусгаж чадсангүй. Дахин оролдоно уу.", retry: "Дахин оролдох",
      success: "Амжилттай нэвтэрлээ", wait: "Түр хүлээнэ үү…",
      pin: "PIN зөвхөн апп дотор",
      noApp: "Апп байхгүй юу?", download: "Апп татах",
      orgPerson: "Хувь хүн", orgChip: "Байгууллага", orgChipHint: "Нэвтэрсний дараа төлөөлдөг байгууллагаа сонгож бүртгэнэ",
      orgTitle: "Байгууллагаа сонгоно уу", orgSubtitle: "e-ID-д таныг төлөөлөгчөөр бүртгэсэн байгууллагууд. Бүртгүүлсэн байгууллагын анхны админ нь та болно.",
      orgLoading: "Байгууллагуудыг уншиж байна…", orgRegister: "Бүртгүүлэх", orgOpen: "Нээх",
      orgRegistered: "Бүртгэлтэй", orgNotAdmin: "Админ эрхгүй", orgNone: "e-ID-д таны төлөөлдөг байгууллага алга.",
      orgSkip: "Хувиараа үргэлжлүүлэх", orgDone: "бүртгэгдлээ — та анхны админ", orgOpened: "руу орлоо"
    },
    en: {
      button: "Sign in", title: "Sign in with e-ID Mongolia", close: "Close",
      starting: "Starting…",
      qrSteps: ["Scan the QR with e-ID Mongolia", "Check the code matches", "Enter PIN1 and press «Approve»"],
      pushSteps: ["Open the notification on your phone", "Check the code matches", "Enter PIN1 and press «Approve»"],
      sent: "Request sent to the app", openApp: "Open in the e-ID Mongolia app",
      openAppHint: "Open the e-ID Mongolia app and approve the request.",
      code: "Verification code", confirm: ["If the code in the app is different, ", "refuse", " it."],
      devLogin: "Dev sign-in",
      valid: "Valid for", expiredShort: "Expired",
      expiredTitle: "The request expired", newQR: "New QR",
      regTitle: "Sign in with a registration number", regFormat: "2 letters, 8 digits",
      sentHint: "Open the e-ID Mongolia app, check the code and enter your PIN1.",
      or: "or", useReg: "Registration number", useQR: "Sign in with a QR code",
      reg: "Registration number", regPlaceholder: "AA12345678", regHint: "A confirmation request goes to the e-ID Mongolia app on your phone.",
      send: "Send to the app",
      expired: "The request expired.", refused: "The request was refused.",
      error: "Sign-in could not be completed. Please try again.", retry: "Try again",
      success: "Signed in", wait: "One moment…",
      pin: "PIN only in the app",
      noApp: "No app yet?", download: "Get the app",
      orgPerson: "Personal", orgChip: "Organisation", orgChipHint: "After signing in, choose an organisation you represent and register it",
      orgTitle: "Choose your organisation", orgSubtitle: "The organisations e-ID lists you as a representative of. You become the first administrator of the one you register.",
      orgLoading: "Reading your organisations…", orgRegister: "Register", orgOpen: "Open",
      orgRegistered: "Registered", orgNotAdmin: "No admin right", orgNone: "e-ID lists no organisation you represent.",
      orgSkip: "Continue as yourself", orgDone: "is registered — you are its first administrator", orgOpened: "opened"
    }
  };

  // Lucide's strokes, inline: no icon font, no request.
  var ICONS = {
    x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
    phone: '<rect width="14" height="20" x="5" y="2" rx="2" ry="2"/><path d="M12 18h.01"/>',
    qr: '<rect width="5" height="5" x="3" y="3" rx="1"/><rect width="5" height="5" x="16" y="3" rx="1"/><rect width="5" height="5" x="3" y="16" rx="1"/><path d="M21 16h-3a2 2 0 0 0-2 2v3"/><path d="M21 21v.01"/><path d="M12 7v3a2 2 0 0 1-2 2H7"/><path d="M3 12h.01"/><path d="M12 3h.01"/><path d="M12 16v.01"/><path d="M16 12h1"/><path d="M21 12v.01"/><path d="M12 21v-1"/>',
    card: '<path d="M16 10h2"/><path d="M16 14h2"/><path d="M6.17 15a3 3 0 0 1 5.66 0"/><circle cx="9" cy="11" r="2"/><rect x="2" y="5" width="20" height="14" rx="2"/>',
    shield: '<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
    building: '<path d="M6 22V4a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v18Z"/><path d="M6 12H4a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2h2"/><path d="M18 9h2a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2h-2"/><path d="M10 6h4"/><path d="M10 10h4"/><path d="M10 14h4"/><path d="M10 18h4"/>',
    user: '<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>',
    id: '<rect x="3" y="5" width="18" height="14" rx="3"/><circle cx="9" cy="12" r="2.2"/><path d="M14 10h4M14 14h3"/>',
    badge: '<path d="M12 3l8 4v5c0 5-3.5 8-8 9-4.5-1-8-4-8-9V7z"/><path d="M9 12l2 2 4-4"/>',
    pin: '<path d="M12 3l8 4v5c0 5-3.5 8-8 9-4.5-1-8-4-8-9V7z"/>',
    refresh: '<path d="M20 11a8 8 0 1 0-2.3 5.7M20 4v7h-7"/>',
    retry: '<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>'
  };
  function icon(name) {
    var s = el("span", "eidw-i");
    s.setAttribute("aria-hidden", "true");
    s.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' + ICONS[name] + "</svg>";
    return s;
  }

  // e-ID Mongolia's look (the 2026-11 design): each colour a --eid-* variable
  // the page may set, the dark palette under .eidw-dark.
  var CSS =
    ".eidw-btn{display:inline-flex;align-items:center;justify-content:center;gap:12px;width:100%;min-height:var(--eid-btn-h,56px);box-sizing:border-box;padding:0 22px;border:0;border-radius:999px;background:linear-gradient(180deg,#4f93ff,#1557c0);box-shadow:0 16px 30px -14px #1557c0;color:#fff;font:inherit;font-size:16px;font-weight:800;line-height:1.2;white-space:nowrap;cursor:pointer;text-decoration:none}" +
    ".eidw-btn:hover{filter:brightness(1.06)}.eidw-btn:focus-visible{outline:2px solid #1557c0;outline-offset:2px}" +
    ".eidw-mark{display:block;flex:none;height:15px;width:42px}.eidw-sep{flex:none;width:1px;height:20px;background:currentColor;opacity:.35}.eidw-arrow{flex:none;width:16px;height:16px}" +
    ".eidw-btn2{min-height:var(--eid-btn-h,52px);border:1px solid #cfddf5;background:#fff;box-shadow:none;color:#0f2a3d;font-size:15px}.eidw-btn2:hover{filter:none;background:#f5f9ff}.eidw-btn2 .eidw-mark{color:#1557c0;height:14px;width:39.2px}" +
    ".eidw-btn3{min-height:var(--eid-btn-h,44px);gap:10px;padding:0 18px;background:#1557c0;box-shadow:none;color:#fff;font-size:14px}.eidw-btn3:hover{filter:none;background:#124fb0}.eidw-btn3 .eidw-mark{height:12.5px;width:35px}" +
    '.eidw-dialog{--w-a:var(--eid-accent,#1557c0);--w-a2:var(--eid-accent-2,#4f93ff);--w-fg:var(--eid-fg,#0f2a3d);--w-ink2:var(--eid-fg-2,#2b3b55);--w-mu:var(--eid-muted,#4a5872);--w-sub:var(--eid-sub,#7a85a0);--w-s:var(--eid-surface,#fff);--w-s2:var(--eid-surface-2,#f4f7fc);--w-b:var(--eid-border,#e6ebf4);--w-b2:var(--eid-border-2,#eef2f8);--w-b3:#dce3f0;--w-h:var(--eid-hover,#f4f7fc);--w-tint:var(--eid-tint,#e3eeff);--w-head:linear-gradient(180deg,#f5f9ff,#fff);--w-code:linear-gradient(135deg,#f2f7ff,#e3eeff);--w-codeb:#d3e1fb;--w-digitb:#cfddf5;--w-track:#e6ecf7;--w-rail:#dce6f7;--w-ok:#0b7a53;--w-okbg:#e5f6ee;--w-okring:#f2fbf6;--w-warn:#b4570a;--w-warnbg:#fff1e3;--w-warnfg:#8a3f05;--w-err:#b42318;--w-errbg:#fef3f2;--w-mono:var(--eid-mono,"JetBrains Mono Variable","JetBrains Mono",ui-monospace,SFMono-Regular,Menlo,monospace);position:fixed;inset:0;margin:auto;height:fit-content;max-height:calc(100dvh - 2rem);overflow:auto;box-sizing:border-box;border:1px solid var(--w-b);border-radius:28px;padding:0;width:min(680px,calc(100vw - 2rem));background:var(--w-s);color:var(--w-fg);box-shadow:0 50px 110px -40px rgba(15,42,61,.45);font-family:inherit;font-size:14px;line-height:1.45}' +
    ".eidw-dialog *{box-sizing:border-box}.eidw-dialog{container-type:inline-size}" +
    ".eidw-dialog.eidw-dark{--w-fg:var(--eid-fg-dark,#eef2f8);--w-ink2:#cdd6e6;--w-mu:var(--eid-muted-dark,#a3afc6);--w-sub:#7f8aa3;--w-s:var(--eid-surface-dark,#0f1a2a);--w-s2:var(--eid-surface-2-dark,#0b1422);--w-b:var(--eid-border-dark,#1f2c42);--w-b2:#1a2639;--w-b3:#2a3a55;--w-h:var(--eid-hover-dark,#18243a);--w-tint:var(--eid-tint-dark,#13284d);--w-head:linear-gradient(180deg,#132036,#0f1a2a);--w-code:linear-gradient(135deg,#12223d,#13284d);--w-codeb:#24406e;--w-digitb:#2a4677;--w-track:#1f2c42;--w-rail:#24344f;--w-okbg:#0b3324;--w-okring:#0a2a1e;--w-warnbg:#3a2108;--w-warnfg:#f6b26b;--w-errbg:#3b1210;--w-err:#fda29b}" +
    ".eidw-dialog:focus{outline:none}.eidw-dialog::backdrop{background:rgba(15,42,61,.5);backdrop-filter:blur(3px)}" +
    ".eidw-dialog.eidw-inline{position:static;inset:auto;margin:0;width:auto;max-height:none;overflow:visible;border:0;border-radius:0;box-shadow:none;background:transparent}" +
    ".eidw-inline>.eidw-seg{display:flex;width:max-content;margin:0 auto 1rem}.eidw-inline .eidw-body{padding:0}.eidw-inline .eidw-foot{margin-top:1rem;border:0;border-radius:16px}" +
    ".eidw-i{display:inline-flex;flex:none;width:1.125rem;height:1.125rem}.eidw-i svg{width:100%;height:100%}" +
    ".eidw-head{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:16px 18px 16px 20px;border-bottom:1px solid var(--w-b2);background:var(--w-head)}" +
    ".eidw-head>img{height:40px;width:auto;box-sizing:border-box;padding:12px 14px;border-radius:999px;background:var(--w-tint);flex:none;display:block}.eidw-dark .eidw-head>img{background:#fff}" +
    ".eidw-named{flex:1;display:grid;gap:2px;min-width:0}.eidw-head h2{margin:0;font-size:18px;font-weight:800;letter-spacing:-.02em}" +
    ".eidw-named small{color:var(--w-sub);font:600 12px var(--w-mono);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}" +
    ".eidw-x{width:38px;height:38px;flex:none;display:inline-flex;align-items:center;justify-content:center;border:1px solid var(--w-b);border-radius:50%;background:var(--w-s);color:var(--w-fg);cursor:pointer;padding:0}.eidw-x:hover{background:var(--w-h)}.eidw-x .eidw-i{width:16px;height:16px}" +
    ".eidw-body{display:grid;gap:16px;padding:20px}" +
    ".eidw-grid{display:grid;grid-template-columns:minmax(0,2fr) minmax(0,3fr);gap:20px;align-items:stretch}" +
    "" +
    ".eidw-left{display:flex;flex-direction:column;gap:12px;min-width:0}.eidw-right{display:flex;flex-direction:column;justify-content:space-between;gap:14px;min-width:0}" +
    ".eidw-qr{position:relative;flex:1 1 auto;padding:16px;border-radius:22px;background:#fff;border:1px solid var(--w-b);display:flex;align-items:center;justify-content:center;line-height:0}" +
    '.eidw-qr::before,.eidw-qr::after{content:"";position:absolute;width:22px;height:22px;border:3px solid var(--w-a2);border-radius:6px}' +
    ".eidw-qr::before{left:8px;top:8px;border-right:0;border-bottom:0}.eidw-qr::after{right:8px;bottom:8px;border-left:0;border-top:0}" +
    ".eidw-pic svg{display:block;width:180px;height:180px}" +
    ".eidw-scan{position:absolute;left:18px;right:18px;height:2px;border-radius:2px;background:linear-gradient(90deg,transparent,var(--w-a2),transparent);box-shadow:0 0 12px var(--w-a2);animation:eidw-scan 2.6s ease-in-out infinite}" +
    "@keyframes eidw-scan{0%,100%{top:20px}50%{top:calc(100% - 22px)}}" +
    ".eidw-expired{position:absolute;inset:0;border-radius:22px;background:rgba(255,255,255,.94);display:flex;flex-direction:column;align-items:center;justify-content:center;gap:10px;text-align:center;padding:16px;line-height:1.4;color:#0f2a3d}.eidw-expired b{font-size:14px}" +
    ".eidw-qr.is-exp .eidw-scan{display:none}" +
    ".eidw-sm{min-height:38px;display:inline-flex;align-items:center;gap:8px;padding:0 14px;border-radius:999px;border:0;background:linear-gradient(180deg,var(--w-a2),var(--w-a));color:#fff;font:inherit;font-size:13.5px;font-weight:800;cursor:pointer;box-shadow:0 10px 20px -12px var(--w-a)}.eidw-sm .eidw-i{width:14px;height:14px}" +
    ".eidw-timer{display:flex;flex-direction:column;gap:6px;width:100%}" +
    ".eidw-trow{display:flex;justify-content:space-between;font-size:12.5px;font-weight:700;color:var(--w-mu)}.eidw-trow span:last-child{font-family:var(--w-mono);font-variant-numeric:tabular-nums}" +
    ".eidw-bar{height:6px;border-radius:99px;background:var(--w-track);overflow:hidden}.eidw-bar i{display:block;height:100%;border-radius:99px;background:linear-gradient(90deg,var(--w-a2),var(--w-a));transition:width 1s linear}" +
    ".eidw-timer.is-low .eidw-bar i{background:var(--w-warn)}" +
    ".eidw-code{position:relative;overflow:hidden;padding:16px;border-radius:20px;background:var(--w-code);border:1px solid var(--w-codeb);display:flex;flex-direction:column;gap:12px;text-align:left}" +
    '.eidw-code::after{content:"";position:absolute;right:-40px;top:-50px;width:160px;height:160px;border-radius:50%;background:radial-gradient(closest-side,rgba(79,147,255,.25),rgba(79,147,255,0));pointer-events:none}' +
    ".eidw-ctop{position:relative;display:flex;align-items:center;justify-content:space-between;color:var(--w-a)}" +
    ".eidw-ctop small{font-size:11.5px;font-weight:800;letter-spacing:.08em;text-transform:uppercase}" +
    ".eidw-digits{position:relative;display:flex;gap:8px}" +
    ".eidw-digits span{flex:1 1 0;max-width:52px;height:58px;border-radius:14px;background:var(--w-s);border:1px solid var(--w-digitb);box-shadow:0 8px 16px -14px rgba(21,87,192,.6);display:inline-flex;align-items:center;justify-content:center;font:700 28px var(--w-mono);color:var(--w-fg)}" +
    ".eidw-code p{position:relative;margin:0;font-size:12.5px;line-height:1.45;color:var(--w-mu)}.eidw-code p b{color:var(--w-fg)}" +
    ".eidw-steps{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:2px}" +
    ".eidw-steps li{position:relative;display:flex;align-items:center;gap:12px;padding:7px 0;font-size:13.5px;font-weight:600;color:var(--w-ink2)}" +
    '.eidw-steps li:not(:last-child)::after{content:"";position:absolute;left:12px;top:calc(50% + 13px);height:calc(100% - 26px);width:2px;background:var(--w-rail)}' +
    ".eidw-steps b{flex:none;width:26px;height:26px;border-radius:50%;background:var(--w-tint);color:var(--w-a);display:inline-flex;align-items:center;justify-content:center;font:700 12px var(--w-mono)}" +
    ".eidw-sent{display:flex;flex-direction:column;justify-content:center;gap:14px}" +
    ".eidw-sent strong{display:inline-flex;align-items:center;gap:10px;font-size:16px;font-weight:800}" +
    ".eidw-badge{width:40px;height:40px;flex:none;border-radius:12px;background:var(--w-tint);color:var(--w-a);display:inline-flex;align-items:center;justify-content:center}" +
    ".eidw-sent p{margin:0;font-size:13.5px;line-height:1.55;color:var(--w-mu)}" +
    ".eidw-done{display:flex;flex-direction:column;align-items:center;gap:8px;padding:24px 0 12px;text-align:center}" +
    ".eidw-ok{width:72px;height:72px;border-radius:50%;background:var(--w-okbg);color:var(--w-ok);display:inline-flex;align-items:center;justify-content:center;box-shadow:0 0 0 10px var(--w-okring);margin-bottom:10px}.eidw-ok .eidw-i{width:32px;height:32px}" +
    ".eidw-done strong{font-size:18px;font-weight:800}.eidw-done span{color:var(--w-mu);font-size:13.5px}" +
    ".eidw-alert{margin:0;padding:12px 14px;border-radius:14px;font-size:13px;background:var(--w-errbg);color:var(--w-err)}" +
    ".eidw-primary{min-height:50px;display:inline-flex;align-items:center;justify-content:center;gap:10px;padding:0 22px;border-radius:999px;border:0;background:linear-gradient(180deg,var(--w-a2),var(--w-a));color:#fff;font:inherit;font-size:15px;font-weight:800;cursor:pointer;box-shadow:0 14px 26px -14px var(--w-a);text-decoration:none}.eidw-primary:hover{filter:brightness(1.04)}" +
    ".eidw-form{display:flex;flex-direction:column;gap:16px;padding:4px 8px}" +
    ".eidw-ftitle{display:flex;flex-direction:column;gap:4px}.eidw-ftitle b{font-size:18px}.eidw-ftitle span{font-size:13.5px;color:var(--w-mu)}" +
    ".eidw-form label{display:flex;flex-direction:column;gap:8px;font-size:13px;font-weight:700}" +
    ".eidw-field{position:relative;display:block}.eidw-field .eidw-i{position:absolute;left:16px;top:18px;width:16px;height:16px;color:var(--w-fg)}" +
    ".eidw-form input{width:100%;height:52px;padding:0 16px 0 46px;border-radius:999px;border:1px solid var(--w-b3);background:var(--w-s);font:500 16px var(--w-mono);letter-spacing:.06em;text-transform:uppercase;color:var(--w-fg)}" +
    ".eidw-form input:focus{outline:none;border-color:var(--w-a);box-shadow:0 0 0 3px rgba(21,87,192,.22)}" +
    ".eidw-frow{display:flex;align-items:center;flex-wrap:wrap;gap:12px}.eidw-frow span{font-size:12.5px;color:var(--w-sub)}" +
    ".eidw-foot{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:14px 20px;border-top:1px solid var(--w-b2);background:var(--w-s2)}" +
    ".eidw-other{min-height:42px;display:inline-flex;align-items:center;gap:8px;padding:0 16px;border-radius:999px;border:1px solid var(--w-b3);background:var(--w-s);color:var(--w-fg);font:inherit;font-size:13.5px;font-weight:700;cursor:pointer;white-space:nowrap}.eidw-other:hover{border-color:#bcd3f7}.eidw-other .eidw-i{width:16px;height:16px}" +
    ".eidw-alt{display:flex;align-items:center;flex-wrap:wrap;gap:10px}.eidw-alt:empty{display:none}.eidw-demo{display:inline-flex;align-items:center;gap:6px;white-space:nowrap;border:1px dashed #bcd3f7;background:#f5f9ff;color:var(--w-a);border-radius:999px;padding:6px 12px;font:inherit;font-size:12px;font-weight:700;cursor:pointer}.eidw-demo:hover{background:var(--w-tint)}.eidw-demo:disabled{opacity:.6;cursor:default}.eidw-demo .eidw-i{width:14px;height:14px}" +
    ".eidw-note{display:inline-flex;align-items:center;gap:8px;margin:0 0 0 auto;font-size:12.5px;font-weight:600;color:var(--w-mu);white-space:nowrap}.eidw-note .eidw-i{width:15px;height:15px;color:var(--w-ok)}" +
    ".eidw-note a{color:var(--w-a);font-weight:700;text-decoration:none}.eidw-note a:hover{text-decoration:underline}" +
    ".eidw-sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}" +
    ".eidw-spin{width:1.125rem;height:1.125rem;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:eidw-spin .8s linear infinite}" +
    "@keyframes eidw-spin{to{transform:rotate(360deg)}}.eidw-status{display:flex;align-items:center;justify-content:center;gap:.5rem;padding:2.5rem 0;color:var(--w-mu)}" +
    ".eidw-handoff{display:flex;flex-direction:column;gap:14px}" +
    "@container (max-width:560px){.eidw-grid{gap:14px}.eidw-qr{padding:10px;border-radius:18px}.eidw-qr::before,.eidw-qr::after{width:16px;height:16px;border-width:2px}.eidw-qr::before{left:6px;top:6px}.eidw-qr::after{right:6px;bottom:6px}.eidw-pic svg{width:118px;height:118px}.eidw-right{gap:10px}.eidw-code{padding:12px;border-radius:16px;gap:8px}.eidw-ctop small{font-size:10.5px}.eidw-digits{gap:6px}.eidw-digits span{max-width:42px;height:46px;border-radius:11px;font-size:22px}.eidw-code p{font-size:12px}.eidw-steps li{padding:4px 0;gap:10px;font-size:12.5px}.eidw-steps b{width:22px;height:22px;font-size:11px}.eidw-steps li:not(:last-child)::after{left:10px;top:calc(50% + 11px);height:calc(100% - 22px)}}@container (max-width:340px){.eidw-grid{grid-template-columns:1fr}.eidw-left{align-items:center}.eidw-left .eidw-timer{width:100%}.eidw-pic svg{width:160px;height:160px}.eidw-foot{flex-direction:column;align-items:stretch;text-align:center}.eidw-note{justify-content:center;flex-wrap:wrap;margin:0;white-space:normal}.eidw-other{justify-content:center}.eidw-alt{justify-content:center}}" +
    ".eidw-seg{display:inline-flex;flex:none;padding:3px;gap:2px;border-radius:999px;background:var(--w-s2,#f4f7fc);border:1px solid var(--w-b,#e6ebf4);font-size:14px}" +
    ".eidw-seg button{display:inline-flex;align-items:center;gap:6px;min-height:30px;padding:0 12px;border:0;border-radius:999px;background:transparent;color:var(--w-mu,#4a5872);font:inherit;font-size:12.5px;font-weight:700;cursor:pointer;white-space:nowrap}" +
    ".eidw-seg .eidw-i{width:15px;height:15px}.eidw-seg button:hover{color:var(--w-fg,#0f2a3d)}" +
    ".eidw-seg button[aria-checked=true]{background:var(--w-s,#fff);color:var(--w-a,#1557c0);box-shadow:0 1px 3px rgba(15,42,61,.15)}" +
    ".eidw-orgs{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;border:1px solid var(--w-b);border-radius:16px;overflow:hidden}" +
    ".eidw-orgs li{display:flex;align-items:center;gap:12px;padding:12px 14px}.eidw-orgs li+li{border-top:1px solid var(--w-b2)}" +
    ".eidw-orgs li>span{flex:1;min-width:0;display:grid;gap:2px}.eidw-orgs b{font-size:14px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.eidw-orgs small{font-size:12px;color:var(--w-mu)}" +
    ".eidw-orgs em{font-style:normal;font-size:12px;font-weight:700;color:var(--w-sub);white-space:nowrap}.eidw-orgs .eidw-primary{min-height:38px;padding:0 16px;font-size:13.5px}" +
    "@container (max-width:560px){.eidw-seg button{padding:0 9px}}" +
    "@media (prefers-reduced-motion:reduce){.eidw-scan{animation:none}}";

  // e-ID Mongolia's wordmark, served beside this script.
  var WORDMARK = document.currentScript ? new URL("eid-wordmark.svg", document.currentScript.src).href : "/eid-wordmark.svg";
  // The same wordmark inline, in the text colour, for the button.
  var MARK = '<svg aria-label="e-ID" role="img" viewBox="0 0 128.62 45.93" class="eidw-mark"><g fill="currentColor" transform="translate(-890 -2074.28)"><path d="M 965.792969 2120.210938 L 970.386719 2120.210938 C 971.65625 2120.210938 972.683594 2119.183594 972.683594 2117.914062 L 972.683594 2076.570312 C 972.683594 2075.304688 971.65625 2074.277344 970.386719 2074.277344 L 965.792969 2074.277344 C 964.523438 2074.277344 963.496094 2075.304688 963.496094 2076.570312 L 963.496094 2117.914062 C 963.496094 2119.183594 964.523438 2120.210938 965.792969 2120.210938"/><path d="M 938.230469 2101.835938 L 952.011719 2101.835938 C 953.28125 2101.835938 954.308594 2100.808594 954.308594 2099.539062 L 954.308594 2094.945312 C 954.308594 2093.675781 953.28125 2092.648438 952.011719 2092.648438 L 938.230469 2092.648438 C 936.964844 2092.648438 935.933594 2093.675781 935.933594 2094.945312 L 935.933594 2099.539062 C 935.933594 2100.808594 936.964844 2101.835938 938.230469 2101.835938"/><path d="M 1001.589844 2074.277344 L 984.167969 2074.277344 C 982.898438 2074.277344 981.871094 2075.304688 981.871094 2076.570312 L 981.871094 2108.726562 C 981.871094 2109.996094 982.898438 2111.023438 984.167969 2111.023438 L 988.761719 2111.023438 C 990.027344 2111.023438 991.058594 2109.996094 991.058594 2108.726562 L 991.058594 2085.757812 C 991.058594 2084.492188 992.085938 2083.460938 993.355469 2083.460938 L 1007.136719 2083.460938 C 1008.402344 2083.460938 1009.433594 2084.492188 1009.433594 2085.757812 L 1009.433594 2108.726562 C 1009.433594 2109.996094 1008.402344 2111.023438 1007.136719 2111.023438 L 993.355469 2111.023438 C 992.085938 2111.023438 991.058594 2112.050781 991.058594 2113.320312 L 991.058594 2117.914062 C 991.058594 2119.183594 992.085938 2120.210938 993.355469 2120.210938 L 1001.589844 2120.210938 C 1002.199219 2120.210938 1002.78125 2119.96875 1003.214844 2119.539062 L 1017.945312 2104.804688 C 1018.375 2104.375 1018.617188 2103.792969 1018.617188 2103.183594 L 1018.617188 2091.304688 C 1018.617188 2090.695312 1018.375 2090.109375 1017.945312 2089.679688 L 1003.214844 2074.949219 C 1002.78125 2074.519531 1002.199219 2074.277344 1001.589844 2074.277344"/><path d="M 899.1875 2076.570312 L 899.1875 2081.167969 C 899.1875 2082.433594 900.214844 2083.464844 901.484375 2083.464844 L 915.265625 2083.464844 C 916.53125 2083.464844 917.5625 2084.492188 917.5625 2085.757812 L 917.5625 2090.351562 C 917.5625 2091.621094 916.53125 2092.648438 915.265625 2092.648438 L 901.484375 2092.648438 C 900.214844 2092.648438 899.1875 2091.621094 899.1875 2090.351562 L 899.1875 2085.757812 C 899.1875 2084.492188 898.160156 2083.464844 896.890625 2083.464844 L 892.296875 2083.464844 C 891.027344 2083.464844 890 2084.492188 890 2085.757812 L 890 2103.183594 C 890 2103.792969 890.242188 2104.375 890.671875 2104.804688 L 905.40625 2119.539062 C 905.835938 2119.96875 906.417969 2120.210938 907.027344 2120.210938 L 924.449219 2120.210938 C 925.71875 2120.210938 926.746094 2119.183594 926.746094 2117.914062 L 926.746094 2113.320312 C 926.746094 2112.050781 925.71875 2111.023438 924.449219 2111.023438 L 901.484375 2111.023438 C 900.214844 2111.023438 899.1875 2109.996094 899.1875 2108.726562 L 899.1875 2104.132812 C 899.1875 2102.863281 900.214844 2101.835938 901.484375 2101.835938 L 924.449219 2101.835938 C 925.71875 2101.835938 926.746094 2100.808594 926.746094 2099.539062 L 926.746094 2091.304688 C 926.746094 2090.695312 926.507812 2090.109375 926.074219 2089.679688 L 911.34375 2074.949219 C 910.914062 2074.515625 910.328125 2074.277344 909.71875 2074.277344 L 901.484375 2074.277344 C 900.214844 2074.277344 899.1875 2075.304688 899.1875 2076.570312"/></g></svg>';
  var DOWNLOAD = "https://eidmongolia.mn";

  function qrSVG(text) {
    var qr = qrcodegen.QrCode.encodeText(text, qrcodegen.QrCode.Ecc.MEDIUM), n = qr.size, d = "";
    for (var y = 0; y < n; y++) for (var x = 0; x < n; x++) if (qr.getModule(x, y)) d += "M" + x + " " + y + "h1v1h-1z";
    return '<svg viewBox="0 0 ' + n + " " + n + '" shape-rendering="crispEdges" role="img" aria-label="QR"><path fill="#0f2a3d" d="' + d + '"/></svg>';
  }

  // Only a phone holds the e-ID app: a tablet (an iPad, or Android without
  // "Mobile") is a second screen and gets the QR code like a desktop.
  // Where e-ID's app is (docs/FRONTEND_MODERN.md, THE RULE): Safari and Android take the CA's https link (the OS hands
  // it to the app); Chrome, Firefox, Edge… on an iPhone do not, and would load the CA's /dl page — so there it is the
  // app's own address, the one that page goes to. src/shared/eid-app.ts is the same function.
  function appHref(link) {
    var ua = navigator.userAgent;
    return /iPhone|iPod|iPad/.test(ua) && /CriOS|FxiOS|EdgiOS|OPiOS|OPT\/|GSA\/|DuckDuckGo/.test(ua) ? "eidmongolia://approve?deviceLink=" + encodeURIComponent(link) : link;
  }
  function isPhone() {
    var ua = navigator.userAgent;
    return /iPhone|iPod/i.test(ua) || /Android.*Mobile/i.test(ua);
  }

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function ensureCSS() {
    if (document.getElementById("eidw-css")) return;
    var s = el("style");
    s.id = "eidw-css";
    s.textContent = CSS;
    document.head.appendChild(s);
  }

  // Dark when the page says so (a "dark" class or data-theme="dark" on <html>,
  // as most theme switches leave it), or, with theme "auto", when the system is.
  function darkPage(theme) {
    if (theme === "dark") return true;
    if (theme === "light") return false;
    var root = document.documentElement;
    if (root.classList.contains("dark") || root.getAttribute("data-theme") === "dark") return true;
    return theme === "auto" && !!window.matchMedia && matchMedia("(prefers-color-scheme: dark)").matches;
  }

  /**
   * mount(element, options) draws the button in element and returns { destroy }.
   *
   * options: api (base URL of your backend's e-ID routes, default ""), startPath,
   * startIdPath, pollPath, qrPath, mePath (defaults /auth/eid/start, /auth/eid/start-id,
   * /auth/eid/poll, /auth/eid/qr, /auth/me), callbackUrl (the page the e-ID app
   * returns a phone to; default <origin>/auth/eid/callback), lang ("mn" | "en"),
   * mockApprovePath (the mock rail's approval, default /auth/eid/mock-approve: a
   * start that answers `mock` gets a «Dev нэвтрэх» button), label, variant ("secondary": e-ID's white button; "small": its light one), downloadUrl (where «e-ID Mongolia татах» goes), theme ("light" |
   * "dark" | "auto"; default: the page's own dark class), registration (false: QR
   * only, no registration number), onStart(session), onSuccess(result),
   * onError(error), inline (true: no button and no dialog — the sign-in is
   * drawn in element itself and starts at once, for a page that has its own
   * place for it; open() starts it again), organisations (true: a «Хувь хүн | Байгууллага»
   * switch — on «Байгууллага», the sign-in ends by choosing an organisation e-ID lists the
   * person under, registering it with them as its first administrator and
   * switching to it; needs representationsPath, foundPath and switchPath, default
   * /me/representations, /me/organisations, /auth/switch-tenant), switchSlot (inline: a
   * selector for where in the host's own head that switch goes), body (fields sent with every POST
   * besides the widget's own — a binding token, say). Every call goes to your backend
   * with its cookies; the e-ID secret stays there.
   */
  function mount(host, options) {
    var o = options || {};
    var t = TEXT[o.lang] || TEXT.mn;
    var api = (o.api || "").replace(/\/$/, "");
    var path = {
      start: o.startPath || "/auth/eid/start", startId: o.startIdPath || "/auth/eid/start-id",
      poll: o.pollPath || "/auth/eid/poll", qr: o.qrPath || "/auth/eid/qr", me: o.mePath || "/auth/me",
      mockApprove: o.mockApprovePath || "/auth/eid/mock-approve",
      representations: o.representationsPath || "/me/representations",
      found: o.foundPath || "/me/organisations", switchTenant: o.switchPath || "/auth/switch-tenant"
    };
    ensureCSS();

    function call(p, body, signal) {
      return fetch(api + p, {
        method: body === undefined ? "GET" : "POST", credentials: "include", signal: signal,
        headers: { "Content-Type": "application/json", "Accept-Language": o.lang || "mn" },
        body: body === undefined ? undefined : JSON.stringify(Object.assign({}, o.body || {}, body))
      }).then(function (res) {
        return res.json().catch(function () { return {}; }).then(function (data) {
          if (!res.ok) { // The server's own words when it gave any; otherwise the reader's
          // language, never a bare English "request failed".
          var e = new Error(data.error || data.message || t.error); e.status = res.status; e.code = data.code; throw e; }
          return data;
        });
      });
    }

    // e-ID Mongolia's button (the 2026-11 design), one of three: blue — the
    // wordmark in white, a rule, «Нэвтрэх», an arrow; "secondary" — white, the
    // wordmark in blue, «Mongolia»; "small" — dark blue, the wordmark in white, «Нэвтрэх».
    var second = o.variant === "secondary", small = o.variant === "small";
    var button = el("button", second ? "eidw-btn eidw-btn2" : small ? "eidw-btn eidw-btn3" : "eidw-btn");
    button.type = "button";
    button.insertAdjacentHTML("beforeend", MARK);
    if (!second && !small) button.appendChild(el("span", "eidw-sep"));
    button.appendChild(document.createTextNode(o.label || (second ? "Mongolia" : t.button)));
    if (!second && !small) button.insertAdjacentHTML("beforeend", '<svg class="eidw-arrow" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h14M13 6l6 6-6 6"/></svg>');
    if (!o.inline) host.appendChild(button);

    var dialog = el(o.inline ? "div" : "dialog", o.inline ? "eidw-dialog eidw-inline" : "eidw-dialog");
    dialog.setAttribute("aria-label", t.title);
    // The wordmark beside the heading already says e-ID, so the heading is just
    // «Нэвтрэх»; the dialog keeps the full name (t.title) as its label.
    var head = el("div", "eidw-head"), logo = el("img"), title = el("h2", null, t.button), x = el("button", "eidw-x");
    logo.src = WORDMARK;
    logo.alt = "e-ID";
    x.type = "button";
    x.setAttribute("aria-label", t.close);
    x.appendChild(icon("x"));
    var named = el("div", "eidw-named");
    named.appendChild(title);
    named.appendChild(el("small", null, location.hostname));
    head.appendChild(logo);
    head.appendChild(named);
    // «Байгууллага»: pressed, the sign-in ends by choosing an organisation the
    // person represents (e-ID's representations) and opening it with them as its
    // first administrator. Only where the backend has those routes (organisations).
    // Not on a phone: there the sign-in hands over to the e-ID app, and the
    // organisation is registered where its QR is scanned (a desktop, a tablet).
    // A switch of two: «Хувь хүн» (the default) or «Байгууллага».
    var orgMode = false, seg = null;
    if (o.organisations && !isPhone()) {
      seg = el("div", "eidw-seg");
      seg.setAttribute("role", "radiogroup");
      seg.title = t.orgChipHint;
      [[false, "user", t.orgPerson], [true, "building", t.orgChip]].forEach(function (opt) {
        var b = el("button");
        b.type = "button";
        b.setAttribute("role", "radio");
        b.setAttribute("aria-checked", String(opt[0] === orgMode));
        b.appendChild(icon(opt[1]));
        b.appendChild(el("span", null, opt[2]));
        b.addEventListener("click", function () {
          orgMode = opt[0];
          seg.querySelectorAll("button").forEach(function (x) { x.setAttribute("aria-checked", String(x === b)); });
        });
        seg.appendChild(b);
      });
      head.appendChild(seg);
    }
    head.appendChild(x);
    var body = el("div", "eidw-body");
    // The foot: the other way in on the left (filled by render), the PIN
    // line and where to get the app on the right.
    var foot = el("div", "eidw-foot"), alt = el("div", "eidw-alt"), info = el("p", "eidw-note"), link = el("a", null, t.download);
    link.href = o.downloadUrl || DOWNLOAD;
    link.target = "_blank";
    link.rel = "noopener";
    link.title = t.noApp;
    info.appendChild(icon("pin"));
    info.appendChild(el("span", null, t.pin + " · "));
    info.appendChild(link);
    foot.appendChild(alt);
    foot.appendChild(info);
    if (!o.inline) dialog.appendChild(head);
    // Inline, the host's card draws the head; the switch still leads the widget.
    // The host may name a place for the switch in its own head (switchSlot, a selector).
    else if (seg) (o.switchSlot && document.querySelector(o.switchSlot) || dialog).appendChild(seg);
    dialog.appendChild(body);
    dialog.appendChild(foot);
    (o.inline ? host : document.body).appendChild(dialog);

    var ticket = 0, control = null, timers = [];
    function stop() {
      ticket++;
      if (control) control.abort();
      control = null;
      timers.forEach(clearInterval);
      timers = [];
    }
    function render(nodes) {
      body.textContent = "";
      alt.textContent = "";
      // The other way in and the mock rail's «Dev нэвтрэх» go to the foot.
      nodes.forEach(function (n) { if (n) (n.classList.contains("eidw-other") || n.classList.contains("eidw-demo") ? alt : body).appendChild(n); });
    }
    function btn(cls, iconName, text, onClick) {
      var b = el("button", cls);
      b.type = "button";
      if (iconName) b.appendChild(icon(iconName));
      b.appendChild(document.createTextNode(text));
      b.addEventListener("click", onClick);
      return b;
    }
    // «эсвэл» and the other way in.
    function other(mode) {
      if (o.registration === false) return [];
      return [mode === "qr"
        ? btn("eidw-other", "id", t.useReg, showReg)
        : btn("eidw-other", "qr", t.useQR, startQR)];
    }
    function steps(list) {
      var ol = el("ol", "eidw-steps");
      list.forEach(function (s, i) { var li = el("li"); li.appendChild(el("b", null, String(i + 1))); li.appendChild(el("span", null, s)); ol.appendChild(li); });
      return ol;
    }
    function fail(mode, message) {
      stop();
      render([el("p", "eidw-alert", message), btn("eidw-primary", "retry", t.retry, mode === "qr" ? startQR : showReg)].concat(other(mode)));
      if (o.onError) o.onError(new Error(message));
    }

    function waitFor(session, mode) {
      var mine = ++ticket, failures = 0;
      var deadline = Date.parse(session.expires_at || "") || Date.now() + 180000, total = Math.max(1, deadline - Date.now());
      var phone = isPhone(), handoff = mode === "qr" && phone && session.device_link;
      var frame = null, pic = null, expiredBox = null;
      // The code as the app shows it, a box per digit; read out whole.
      var code = el("div", "eidw-code"), top = el("div", "eidw-ctop"), digits = el("div", "eidw-digits"), vc = String(session.verification_code || "");
      top.appendChild(el("small", null, t.code));
      top.appendChild(icon("badge"));
      digits.setAttribute("aria-hidden", "true");
      vc.split("").forEach(function (c) { digits.appendChild(el("span", null, c)); });
      var hint = el("p");
      hint.appendChild(document.createTextNode(t.confirm[0]));
      hint.appendChild(el("b", null, t.confirm[1]));
      hint.appendChild(document.createTextNode(t.confirm[2]));
      code.appendChild(top);
      code.appendChild(digits);
      code.appendChild(el("span", "eidw-sr", t.code + ": " + vc));
      code.appendChild(hint);
      // «Хүчинтэй 2:58» over a bar that drains, amber for the last half minute.
      var timer = el("div", "eidw-timer"), trow = el("div", "eidw-trow"), label = el("span", null, t.valid), count = el("span");
      var bar = el("div", "eidw-bar"), fill = el("i");
      trow.appendChild(label);
      trow.appendChild(count);
      bar.appendChild(fill);
      timer.appendChild(trow);
      timer.appendChild(bar);

      // The mock rail waits for an approval, as a real one waits for a phone:
      // «Dev нэвтрэх», in the foot beside the other way in, gives it (only
      // where the start said mock — never in production); the poll below then
      // finishes the sign-in.
      var dev = null;
      if (session.mock) {
        dev = btn("eidw-demo", "check", t.devLogin, function () {
          dev.disabled = true;
          call(path.mockApprove, { session_id: session.session_id }).then(null, function () { dev.disabled = false; });
        });
      }

      var nodes = [];
      if (handoff) {
        var box = el("div", "eidw-handoff"), a = el("a", "eidw-primary");
        a.href = appHref(session.device_link);
        a.appendChild(icon("phone"));
        a.appendChild(document.createTextNode(t.openApp));
        box.appendChild(a);
        box.appendChild(steps([t.openAppHint].concat(t.qrSteps.slice(1))));
        box.appendChild(code);
        box.appendChild(timer);
        nodes.push(box);
      } else if (mode === "qr" && session.device_link_url) {
        // QR and its timer on the left; the code and the steps on the right.
        frame = el("div", "eidw-qr");
        pic = el("div", "eidw-pic");
        pic.innerHTML = qrSVG(session.device_link_url);
        frame.appendChild(pic);
        var scan = el("span", "eidw-scan");
        scan.setAttribute("aria-hidden", "true");
        frame.appendChild(scan);
        var grid = el("div", "eidw-grid"), left = el("div", "eidw-left"), right = el("div", "eidw-right");
        left.appendChild(frame);
        left.appendChild(timer);
        right.appendChild(code);
        right.appendChild(steps(t.qrSteps));
        grid.appendChild(left);
        grid.appendChild(right);
        nodes.push(grid);
      } else {
        // A request sent to the phone: what happened and the timer, beside the code.
        var sent = el("div", "eidw-sent"), title = el("strong"), badge = el("span", "eidw-badge");
        badge.appendChild(icon("phone"));
        title.appendChild(badge);
        title.appendChild(document.createTextNode(t.sent));
        sent.appendChild(title);
        sent.appendChild(el("p", null, t.sentHint));
        sent.appendChild(timer);
        var g2 = el("div", "eidw-grid eidw-grid2"), r2 = el("div", "eidw-right");
        r2.appendChild(code);
        g2.appendChild(sent);
        g2.appendChild(r2);
        nodes.push(g2);
      }
      render(nodes.concat(other(mode), dev ? [dev] : []));

      // A QR that ran out: covered, with a new one a click away.
      function expireQR() {
        stop();
        if (dev) dev.remove();
        label.textContent = t.expiredShort;
        frame.classList.add("is-exp");
        expiredBox = el("div", "eidw-expired");
        expiredBox.appendChild(el("b", null, t.expiredTitle));
        expiredBox.appendChild(btn("eidw-sm", "refresh", t.newQR, startQR));
        frame.appendChild(expiredBox);
      }
      function tick() {
        var ms = Math.max(0, deadline - Date.now()), s = Math.ceil(ms / 1000);
        count.textContent = Math.floor(s / 60) + ":" + ("0" + (s % 60)).slice(-2);
        fill.style.width = (100 * ms / total).toFixed(2) + "%";
        timer.classList.toggle("is-low", s <= 30);
        if (s === 0 && mine === ticket) frame ? expireQR() : fail(mode, t.expired);
      }
      tick();
      timers.push(setInterval(tick, 1000));
      // A v3 QR code is valid for seconds: redrawn from the backend once a second.
      if (frame && session.qr_refresh) {
        timers.push(setInterval(function () {
          if (document.visibilityState === "hidden") return;
          call(path.qr, { session_id: session.session_id }).then(function (r) {
            if (mine === ticket && r.device_link_url) pic.innerHTML = qrSVG(r.device_link_url);
          }, function () { /* keep the last frame; the next second tries again */ });
        }, 1000));
      }

      function done(r) {
        stop();
        if (orgMode) return chooseOrganisation(r);
        finish(r, t.success);
      }
      var spentAgain = 0;
      (function poll() {
        if (mine !== ticket) return;
        control = new AbortController();
        call(path.poll, { session_id: session.session_id }, control.signal).then(function (r) {
          if (mine !== ticket) return;
          failures = 0;
          if (r.state === "COMPLETE") return done(r);
          if (r.state === "EXPIRED") return frame ? expireQR() : fail(mode, t.expired);
          if (r.state === "REFUSED") return fail(mode, t.refused);
          setTimeout(poll, 400);
        }, function (err) {
          if (mine !== ticket || err.name === "AbortError") return;
          // The platform refusing this person (a private platform): its words, at once.
          if (err.status === 403 && err.code === "SIGN_IN_REFUSED") return fail(mode, err.message);
          // On a phone the tab the e-ID app opened can finish the session first;
          // the browser is signed in all the same.
          // Spent already: signed in by another tab of this browser (/auth/me), or asked again — the API signs this
          // browser in again for a while when the answer of the poll that spent it never landed (a poll left open
          // while iOS suspended the browser; eid_flow_refinish, docs/LOGIN_PATHS.md).
          if (err.status === 403) {
            return call(path.me).then(function (me) { if (mine === ticket) done({ state: "COMPLETE", me: me }); },
              function () {
                if (mine !== ticket) return;
                if (++spentAgain <= 3) return setTimeout(poll, 1000);
                fail(mode, t.error);
              });
          }
          if (++failures > 3) return fail(mode, t.error);
          setTimeout(poll, 1500);
        });
      })();
    }

    function finish(r, headline) {
      var box = el("div", "eidw-done"), badge = el("div", "eidw-ok");
      badge.appendChild(icon("check"));
      box.appendChild(badge);
      box.appendChild(el("strong", null, headline));
      box.appendChild(el("span", null, t.wait));
      render([box]);
      if (o.onSuccess) o.onSuccess(r);
    }

    // Signed in with «Байгууллага» pressed: the organisations e-ID lists this
    // person under. One they may found is registered (they become its first
    // administrator) and the session moves to it; one already here is opened.
    function chooseOrganisation(r) {
      var mine = ticket;
      // The choice is made: the switch has nothing left to switch.
      if (seg) seg.style.display = "none";
      var skip = btn("eidw-other", "user", t.orgSkip, function () { finish(r, t.success); });
      render([(function () { var s = el("div", "eidw-status"); s.appendChild(el("span", "eidw-spin")); s.appendChild(document.createTextNode(t.orgLoading)); return s; })(), skip]);
      call(path.representations).then(function (data) {
        if (mine !== ticket) return;
        var reps = (data && data.representations) || [];
        var headline = el("div", "eidw-ftitle");
        headline.appendChild(el("b", null, t.orgTitle));
        headline.appendChild(el("span", null, t.orgSubtitle));
        if (!reps.length) return render([headline, el("p", "eidw-alert", t.orgNone), skip]);
        var list = el("ul", "eidw-orgs"), problem = el("p", "eidw-alert");
        problem.hidden = true;
        reps.forEach(function (rep) {
          var li = el("li"), who = el("span");
          who.appendChild(el("b", null, rep.name || rep.register));
          who.appendChild(el("small", null, [rep.register, rep.role].filter(Boolean).join(" · ")));
          li.appendChild(who);
          if (rep.can_found) {
            li.appendChild(btn("eidw-primary", "building", t.orgRegister, function (e) {
              var pressed = e.currentTarget;
              pressed.disabled = true;
              problem.hidden = true;
              call(path.found, { register: rep.register, slug: "" }).then(function (made) {
                enter(made.workspace_id, (made.workspace_name || rep.name) + " " + t.orgDone);
              }, function (err) { pressed.disabled = false; problem.textContent = err.message || t.error; problem.hidden = false; });
            }));
          } else if (rep.registered && rep.workspace_id) {
            li.appendChild(btn("eidw-other", null, t.orgOpen, function () { enter(rep.workspace_id, (rep.name || rep.register) + " " + t.orgOpened); }));
          } else {
            li.appendChild(el("em", null, rep.registered ? t.orgRegistered : t.orgNotAdmin));
          }
          list.appendChild(li);
        });
        render([headline, problem, list, skip]);

        function enter(workspaceID, headlineText) {
          call(path.switchTenant, { tenant_id: workspaceID }).then(function () {
            finish(Object.assign({}, r, { workspace_id: workspaceID }), headlineText);
          }, function (err) { problem.textContent = err.message || t.error; problem.hidden = false; });
        }
      }, function (err) {
        if (mine === ticket) render([el("p", "eidw-alert", err.message || t.error), skip]);
      });
    }

    function begin(mode, request) {
      stop();
      var mine = ticket;
      render([(function () { var s = el("div", "eidw-status"); s.appendChild(el("span", "eidw-spin")); s.appendChild(document.createTextNode(t.starting)); return s; })()]);
      request().then(function (session) {
        if (mine !== ticket) return;
        if (o.onStart) o.onStart(session);
        // On the phone that holds the app, hand the session over straight away.
        if (mode === "qr" && isPhone() && session.device_link) window.location.href = appHref(session.device_link);
        waitFor(session, mode);
      }, function (err) {
        if (mine === ticket) fail(mode, err.message || t.error);
      });
    }
    function callback() { return isPhone() ? (o.callbackUrl || location.origin + "/auth/eid/callback") : ""; }
    function startQR() { begin("qr", function () { return call(path.start, { callbackUrl: callback() }); }); }
    function showReg() {
      stop();
      var form = el("form", "eidw-form"), head2 = el("div", "eidw-ftitle"), label = el("label", null, t.reg), field = el("span", "eidw-field"), input = el("input");
      head2.appendChild(el("b", null, t.regTitle));
      head2.appendChild(el("span", null, t.regHint));
      input.required = true;
      input.minLength = 8;
      input.maxLength = 20;
      input.autocomplete = "off";
      input.placeholder = t.regPlaceholder;
      input.setAttribute("aria-label", t.reg);
      field.appendChild(icon("id"));
      field.appendChild(input);
      label.appendChild(field);
      var row = el("div", "eidw-frow"), send = el("button", "eidw-primary", t.send);
      send.type = "submit";
      row.appendChild(send);
      row.appendChild(el("span", null, t.regFormat));
      form.appendChild(head2);
      form.appendChild(label);
      form.appendChild(row);
      form.addEventListener("submit", function (e) {
        e.preventDefault();
        var id = input.value.trim().toUpperCase();
        begin("id", function () { return call(path.startId, { national_id: id, callbackUrl: callback() }); });
      });
      render([form].concat(other("id")));
      input.focus();
    }

    // Focus on the dialog itself, not its first button: a ring round the close
    // button is the first thing anybody would see.
    dialog.tabIndex = -1;
    function open() {
      if (seg) seg.style.display = "";
      dialog.classList.toggle("eidw-dark", darkPage(o.theme));
      if (!o.inline) { dialog.showModal(); dialog.focus(); }
      startQR();
    }
    function close() { stop(); if (!o.inline && dialog.open) dialog.close(); }
    button.addEventListener("click", open);
    x.addEventListener("click", close);
    dialog.addEventListener("close", stop);
    dialog.addEventListener("click", function (e) { if (e.target === dialog) close(); });
    if (o.inline) open();

    return {
      open: open,
      close: close,
      destroy: function () { close(); button.remove(); dialog.remove(); }
    };
  }

  window.EIDLogin = { mount: mount };

  // No-code use: <div data-eid-login data-api="…" data-next="/home"></div>
  function auto() {
    document.querySelectorAll("[data-eid-login]").forEach(function (host) {
      if (host.getAttribute("data-eid-mounted")) return;
      host.setAttribute("data-eid-mounted", "1");
      var d = host.dataset;
      mount(host, {
        api: d.api, lang: d.lang, label: d.label, callbackUrl: d.callbackUrl,
        onSuccess: function (r) {
          host.dispatchEvent(new CustomEvent("eid-login-success", { detail: r, bubbles: true }));
          if (d.next) window.location.assign(d.next);
        },
        onStart: function (s) { host.dispatchEvent(new CustomEvent("eid-login-start", { detail: s, bubbles: true })); },
        onError: function (e) { host.dispatchEvent(new CustomEvent("eid-login-error", { detail: { error: e.message }, bubbles: true })); }
      });
    });
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", auto);
  else auto();
})();
