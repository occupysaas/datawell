"""Takes every email and notes who each is for, a line per address. Only for check-preview.sh."""
import socketserver, sys


class Mail(socketserver.StreamRequestHandler):
    def handle(self):
        say = lambda text: self.wfile.write(text.encode() + b"\r\n")
        say("220 test")
        to = []
        for line in self.rfile:
            word = line[:4].upper()
            if word == b"RCPT":
                to.append(line.split(b"<")[1].split(b">")[0].decode())
            if word == b"DATA":
                say("354 go on")
                for text in self.rfile:
                    if text == b".\r\n":
                        break
                with open(sys.argv[2], "a") as file:
                    file.write("".join(address + "\n" for address in to))
                to = []
            say("221 bye" if word == b"QUIT" else "250 ok")
            if word == b"QUIT":
                return


socketserver.ThreadingTCPServer.allow_reuse_address = True
socketserver.ThreadingTCPServer((sys.argv[1], 18625), Mail).serve_forever()
