#!/usr/bin/env node
// A mail server for this machine that delivers nothing: what the Messaging
// block sends is kept as files. PORT=1025 node dev/mail.mjs DIRECTORY
import { writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { createInterface } from 'node:readline';

const directory = process.argv[2];
let count = 0;
createServer((socket) => {
  let message;
  const say = (line) => socket.write(`${line}\r\n`);
  socket.on('error', () => {});
  say('220 localhost');
  createInterface({ input: socket, crlfDelay: Infinity }).on('line', (line) => {
    if (message) {
      if (line !== '.') return void message.push(line.replace(/^\./, ''));
      writeFileSync(`${directory}/${Date.now()}-${++count}.eml`, message.join('\r\n'));
      message = undefined;
      return say('250 kept');
    }
    const verb = line.slice(0, 4).toUpperCase();
    if (verb === 'DATA') {
      message = [];
      return say('354 go on');
    }
    if (verb === 'QUIT') return socket.end('221 bye\r\n');
    say(verb === 'EHLO' ? '250-localhost\r\n250 8BITMIME' : '250 ok');
  });
}).listen(process.env.PORT, '127.0.0.1');
