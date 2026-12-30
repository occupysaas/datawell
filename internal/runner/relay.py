# Runs inside an environment, for one connection: joins its own input and output
# to Spark. Nothing outside shares a network with the environment.
import os, socket, threading

spark = socket.create_connection(("127.0.0.1", 15002))


def up():
    while data := os.read(0, 65536):
        spark.sendall(data)
    spark.shutdown(socket.SHUT_WR)


threading.Thread(target=up, daemon=True).start()
while data := spark.recv(65536):
    while data:
        data = data[os.write(1, data) :]
os._exit(0)
