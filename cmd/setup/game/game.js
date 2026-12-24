// Bricks client. Runs entirely in the browser -- the server's only
// job is serving this file (and the level JSON / sprites / sounds it
// fetches) from its chain-backed store; there is no server-side rules
// engine, no signed move history, nothing to replay. See
// docs/architecture.md for why this game's backend looks nothing like
// the sibling games' internal/nav-driven ones.
(function () {
  'use strict';

  var LEVEL_FILES = ['levels/level-1.json', 'levels/level-2.json', 'levels/level-3.json'];
  var SOUND_NAMES = ['bounce', 'brick', 'life-lost', 'game-over', 'win'];

  var CANVAS_W = 480, CANVAS_H = 640;
  var WALL = 6;               // left/right/top playfield margin
  var BOARD_TOP = 44;         // brick grid starts below this
  var BRICK_HEIGHT = 22;
  var BRICK_GAP = 3;
  var PADDLE_W = 84, PADDLE_H = 16;
  var PADDLE_Y = CANVAS_H - 36;
  var PADDLE_SPEED = 620;     // px/sec, keyboard
  var BALL_RADIUS = 8;
  var BALL_SPEED = 320;       // px/sec, constant magnitude
  var MAX_DEFLECT_DEG = 60;   // how far off vertical a paddle-edge hit can send the ball

  var canvas = document.getElementById('board');
  var ctx = canvas.getContext('2d');
  var hudLevel = document.getElementById('hud-level');
  var hudScore = document.getElementById('hud-score');
  var hudLives = document.getElementById('hud-lives');
  var overlay = document.getElementById('overlay');
  var overlayTitle = document.getElementById('overlay-title');
  var overlayMessage = document.getElementById('overlay-message');
  var overlayButton = document.getElementById('overlay-button');

  // ---- assets ---------------------------------------------------------

  function loadImage(src) {
    return new Promise(function (resolve, reject) {
      var img = new Image();
      img.onload = function () { resolve(img); };
      img.onerror = reject;
      img.src = src;
    });
  }

  function loadJSON(src) {
    return fetch(src).then(function (r) { return r.json(); });
  }

  // ---- MIDI-via-Web-Audio playback ------------------------------------
  // Ported from sokoban's cmd/server/debug_midi.go feasibility spike
  // (also reused by Blokus/Pipe Mania/Matchstick/Pocket Tanks): a
  // hand-written Standard MIDI File parser feeding a plain oscillator
  // synth, deliberately simple/chiptune-sounding rather than
  // high-fidelity -- proving short placeholder jingles play at all is
  // the point, not audio quality.

  function parseVLQ(bytes, pos) {
    var value = 0, b;
    do {
      b = bytes[pos++];
      value = (value << 7) | (b & 0x7f);
    } while (b & 0x80);
    return [value, pos];
  }

  function parseMidi(bytes) {
    var pos = 0;
    function readStr(n) { var s = ''; for (var i = 0; i < n; i++) s += String.fromCharCode(bytes[pos + i]); pos += n; return s; }
    function readU32() { var v = (bytes[pos] << 24 | bytes[pos + 1] << 16 | bytes[pos + 2] << 8 | bytes[pos + 3]) >>> 0; pos += 4; return v; }
    function readU16() { var v = (bytes[pos] << 8) | bytes[pos + 1]; pos += 2; return v; }

    readStr(4); // 'MThd'
    readU32();  // header length, always 6
    readU16();  // format
    var ntrks = readU16();
    var division = readU16();

    var events = [];
    for (var t = 0; t < ntrks; t++) {
      readStr(4); // 'MTrk'
      var trackLen = readU32();
      var trackEnd = pos + trackLen;
      var timeSec = 0;
      var tempo = 500000;
      var runningStatus = 0;

      while (pos < trackEnd) {
        var r = parseVLQ(bytes, pos);
        var delta = r[0]; pos = r[1];
        timeSec += (delta * tempo) / division / 1e6;

        var statusByte = bytes[pos];
        if (statusByte & 0x80) { runningStatus = statusByte; pos++; }
        else { statusByte = runningStatus; }

        var type = statusByte & 0xf0;
        if (statusByte === 0xff) {
          var metaType = bytes[pos++];
          var lr = parseVLQ(bytes, pos); var len = lr[0]; pos = lr[1];
          if (metaType === 0x51) { tempo = (bytes[pos] << 16) | (bytes[pos + 1] << 8) | bytes[pos + 2]; }
          pos += len;
        } else if (statusByte === 0xf0 || statusByte === 0xf7) {
          var slr = parseVLQ(bytes, pos); pos = slr[1] + slr[0];
        } else if (type === 0x90 || type === 0x80) {
          var note = bytes[pos++], vel = bytes[pos++];
          if (type === 0x90 && vel > 0) events.push({ timeSec: timeSec, type: 'on', note: note, velocity: vel });
          else events.push({ timeSec: timeSec, type: 'off', note: note });
        } else if (type === 0xc0 || type === 0xd0) {
          pos += 1;
        } else {
          pos += 2;
        }
      }
    }
    events.sort(function (a, b) { return a.timeSec - b.timeSec; });
    return events;
  }

  var audioCtx = null;
  function ensureAudioCtx() {
    if (!audioCtx) {
      var AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) return null;
      audioCtx = new AC();
    }
    if (audioCtx.state === 'suspended') audioCtx.resume();
    return audioCtx;
  }

  function playEvents(events) {
    var ac = ensureAudioCtx();
    if (!ac) return;
    var startTime = ac.currentTime + 0.02;
    var active = {};
    events.forEach(function (e) {
      var freq = 440 * Math.pow(2, (e.note - 69) / 12);
      var t = startTime + e.timeSec;
      if (e.type === 'on') {
        var osc = ac.createOscillator();
        osc.type = 'triangle';
        osc.frequency.value = freq;
        var gain = ac.createGain();
        gain.gain.setValueAtTime(0, t);
        gain.gain.linearRampToValueAtTime(0.2, t + 0.01);
        osc.connect(gain).connect(ac.destination);
        osc.start(t);
        active[e.note] = { osc: osc, gain: gain };
      } else {
        var a = active[e.note];
        if (a) {
          a.gain.gain.setValueAtTime(a.gain.gain.value, t);
          a.gain.gain.linearRampToValueAtTime(0, t + 0.03);
          a.osc.stop(t + 0.05);
          delete active[e.note];
        }
      }
    });
  }

  var sounds = {}; // name -> parsed events
  function playSound(name) {
    var events = sounds[name];
    if (events) playEvents(events);
  }

  // ---- game state -------------------------------------------------------

  var sprites = {};
  var paddleX = (CANVAS_W - PADDLE_W) / 2;
  var ball = { x: 0, y: 0, vx: 0, vy: 0 };
  var bricks = [];
  var brickCols = 0, brickRows = 0;
  var levelIndex = 0;
  var score = 0;
  var lives = 3;
  var running = false; // true only while actively simulating (not paused on an overlay)
  var keys = { left: false, right: false };
  var pointerTargetX = null; // set by mouse/touch, null when keyboard should drive instead

  function showOverlay(title, message, buttonText, onClick) {
    overlayTitle.textContent = title;
    overlayMessage.textContent = message;
    overlayButton.textContent = buttonText;
    overlay.hidden = false;
    overlayButton.onclick = function () {
      ensureAudioCtx(); // first-ever click is the user gesture Web Audio needs
      onClick();
    };
  }

  function hideOverlay() {
    overlay.hidden = true;
  }

  function updateHUD() {
    hudLevel.textContent = 'Level ' + (levelIndex + 1);
    hudScore.textContent = 'Score: ' + score;
    hudLives.textContent = 'Lives: ' + lives;
  }

  function resetBallOnPaddle() {
    paddleX = (CANVAS_W - PADDLE_W) / 2;
    ball.x = CANVAS_W / 2;
    ball.y = PADDLE_Y - BALL_RADIUS - 1;
    var angleDeg = 90 - 25; // launch up-and-slightly-right
    launchBall(angleDeg);
  }

  function launchBall(angleFromHorizontalDeg) {
    var rad = angleFromHorizontalDeg * Math.PI / 180;
    ball.vx = BALL_SPEED * Math.cos(rad);
    ball.vy = -BALL_SPEED * Math.sin(rad);
  }

  function loadLevel(index) {
    return loadJSON(LEVEL_FILES[index]).then(function (level) {
      brickCols = level.cols;
      brickRows = level.rows;
      var brickWidth = (CANVAS_W - 2 * WALL - (brickCols - 1) * BRICK_GAP) / brickCols;
      bricks = level.bricks.map(function (b) {
        return {
          x: WALL + b.col * (brickWidth + BRICK_GAP),
          y: BOARD_TOP + b.row * (BRICK_HEIGHT + BRICK_GAP),
          w: brickWidth,
          h: BRICK_HEIGHT,
          color: b.color,
          points: b.points,
          alive: true
        };
      });
      resetBallOnPaddle();
      updateHUD();
    });
  }

  function bricksRemaining() {
    return bricks.some(function (b) { return b.alive; });
  }

  function restartGame() {
    score = 0;
    lives = 3;
    levelIndex = 0;
    loadLevel(levelIndex).then(function () {
      hideOverlay();
      running = true;
    });
  }

  function onLifeLost() {
    running = false;
    lives -= 1;
    updateHUD();
    playSound('life-lost');
    if (lives <= 0) {
      playSound('game-over');
      showOverlay('Game Over', 'Score: ' + score, 'Play Again', restartGame);
      return;
    }
    resetBallOnPaddle();
    showOverlay('Life lost', 'Lives left: ' + lives, 'Continue', function () {
      hideOverlay();
      running = true;
    });
  }

  function onLevelClear() {
    running = false;
    if (levelIndex + 1 >= LEVEL_FILES.length) {
      playSound('win');
      showOverlay('You Win!', 'Final score: ' + score, 'Play Again', restartGame);
      return;
    }
    showOverlay('Level Cleared!', 'Score: ' + score, 'Next Level', function () {
      levelIndex += 1;
      loadLevel(levelIndex).then(function () {
        hideOverlay();
        running = true;
      });
    });
  }

  // ---- input --------------------------------------------------------

  window.addEventListener('keydown', function (e) {
    if (e.key === 'ArrowLeft' || e.key === 'a' || e.key === 'A') { keys.left = true; pointerTargetX = null; }
    if (e.key === 'ArrowRight' || e.key === 'd' || e.key === 'D') { keys.right = true; pointerTargetX = null; }
  });
  window.addEventListener('keyup', function (e) {
    if (e.key === 'ArrowLeft' || e.key === 'a' || e.key === 'A') keys.left = false;
    if (e.key === 'ArrowRight' || e.key === 'd' || e.key === 'D') keys.right = false;
  });

  function canvasXFromClientX(clientX) {
    var rect = canvas.getBoundingClientRect();
    var scale = CANVAS_W / rect.width;
    return (clientX - rect.left) * scale;
  }

  canvas.addEventListener('mousemove', function (e) {
    pointerTargetX = canvasXFromClientX(e.clientX);
  });
  canvas.addEventListener('touchmove', function (e) {
    e.preventDefault();
    if (e.touches.length > 0) pointerTargetX = canvasXFromClientX(e.touches[0].clientX);
  }, { passive: false });

  // ---- update / collision --------------------------------------------

  function update(dt) {
    if (pointerTargetX !== null) {
      paddleX = pointerTargetX - PADDLE_W / 2;
    } else {
      if (keys.left) paddleX -= PADDLE_SPEED * dt;
      if (keys.right) paddleX += PADDLE_SPEED * dt;
    }
    paddleX = Math.max(WALL, Math.min(CANVAS_W - WALL - PADDLE_W, paddleX));

    ball.x += ball.vx * dt;
    ball.y += ball.vy * dt;

    // Walls.
    if (ball.x - BALL_RADIUS < WALL) { ball.x = WALL + BALL_RADIUS; ball.vx = Math.abs(ball.vx); playSound('bounce'); }
    if (ball.x + BALL_RADIUS > CANVAS_W - WALL) { ball.x = CANVAS_W - WALL - BALL_RADIUS; ball.vx = -Math.abs(ball.vx); playSound('bounce'); }
    if (ball.y - BALL_RADIUS < WALL) { ball.y = WALL + BALL_RADIUS; ball.vy = Math.abs(ball.vy); playSound('bounce'); }

    // Paddle -- only while descending, so the ball can't re-trigger a
    // bounce by grazing the paddle's top edge while still rising from a
    // brick hit above it.
    if (ball.vy > 0 &&
        ball.y + BALL_RADIUS >= PADDLE_Y && ball.y + BALL_RADIUS <= PADDLE_Y + PADDLE_H &&
        ball.x >= paddleX && ball.x <= paddleX + PADDLE_W) {
      var rel = ((ball.x - paddleX) / PADDLE_W) * 2 - 1; // -1 (left edge) .. 1 (right edge)
      var angleDeg = 90 - rel * MAX_DEFLECT_DEG;
      launchBall(angleDeg);
      ball.y = PADDLE_Y - BALL_RADIUS - 1;
      playSound('bounce');
    }

    // Bricks -- first overlapping alive brick wins; reflecting vy
    // covers the overwhelmingly common top/bottom hit case, the same
    // simplification classic single-ball Breakout clones make.
    for (var i = 0; i < bricks.length; i++) {
      var b = bricks[i];
      if (!b.alive) continue;
      if (ball.x + BALL_RADIUS > b.x && ball.x - BALL_RADIUS < b.x + b.w &&
          ball.y + BALL_RADIUS > b.y && ball.y - BALL_RADIUS < b.y + b.h) {
        b.alive = false;
        score += b.points;
        ball.vy = -ball.vy;
        playSound('brick');
        updateHUD();
        if (!bricksRemaining()) onLevelClear();
        break;
      }
    }

    if (ball.y - BALL_RADIUS > CANVAS_H) onLifeLost();
  }

  // ---- render ---------------------------------------------------------

  function render() {
    ctx.clearRect(0, 0, CANVAS_W, CANVAS_H);

    ctx.fillStyle = '#0c0c12';
    ctx.fillRect(0, 0, CANVAS_W, CANVAS_H);

    for (var i = 0; i < bricks.length; i++) {
      var b = bricks[i];
      if (!b.alive) continue;
      ctx.fillStyle = b.color;
      ctx.fillRect(b.x, b.y, b.w, b.h);
    }

    if (sprites.paddle) ctx.drawImage(sprites.paddle, paddleX, PADDLE_Y, PADDLE_W, PADDLE_H);
    if (sprites.ball) ctx.drawImage(sprites.ball, ball.x - BALL_RADIUS, ball.y - BALL_RADIUS, BALL_RADIUS * 2, BALL_RADIUS * 2);
  }

  // ---- main loop --------------------------------------------------------

  var lastTime = null;
  function frame(t) {
    if (lastTime === null) lastTime = t;
    var dt = Math.min((t - lastTime) / 1000, 1 / 30); // clamp so a tab-switch stall doesn't teleport the ball
    lastTime = t;

    if (running) update(dt);
    render();
    requestAnimationFrame(frame);
  }

  // ---- startup ----------------------------------------------------------

  Promise.all([
    loadImage('sprites/ball.svg').then(function (img) { sprites.ball = img; }),
    loadImage('sprites/paddle.svg').then(function (img) { sprites.paddle = img; }),
    Promise.all(SOUND_NAMES.map(function (name) {
      return fetch('sounds/' + name + '.mid')
        .then(function (r) { return r.arrayBuffer(); })
        .then(function (buf) { sounds[name] = parseMidi(new Uint8Array(buf)); });
    }))
  ]).then(function () {
    return loadLevel(0);
  }).then(function () {
    running = false; // stay paused behind the start overlay until Play
    showOverlay('Bricks', 'Move: arrows / A-D / mouse / touch. Clear every brick.', 'Play', function () {
      hideOverlay();
      running = true;
    });
    requestAnimationFrame(frame);
  });
})();
