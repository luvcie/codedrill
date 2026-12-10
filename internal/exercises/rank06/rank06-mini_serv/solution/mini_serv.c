// THESE ARE DONE FOR YOU
#include <errno.h>
#include <string.h>
#include <unistd.h>
#include <stdlib.h>
#include <stdio.h>
#include <netdb.h>
#include <sys/socket.h>
#include <netinet/in.h>

// Step 1. Globals
int count = 0;
int max_fd = 0;
int ids[65536];

char *msgs[65536];
char buf_read[1001];
char buf_write[42];

fd_set active_fds;
fd_set read_fds;
fd_set write_fds;

////////////////////////////////////////////////////////////////////////////////
// BEGIN IGNORE THIS CODE
////////////////////////////////////////////////////////////////////////////////

// comes with subject
int extract_message(char **buf, char **msg)
{
    char *newbuf;
    int i;

    *msg = 0;
    if (*buf == 0)
        return (0);
    i = 0;
    while ((*buf)[i])
    {
        if ((*buf)[i] == '\n')
        {
            newbuf = calloc(1, sizeof(*newbuf) * (strlen(*buf + i + 1) + 1));
            if (newbuf == 0)
                return (-1);
            strcpy(newbuf, *buf + i + 1);
            *msg = *buf;
            (*msg)[i + 1] = 0;
            *buf = newbuf;
            return (1);
        }
        i++;
    }
    return (0);
}

// comes with subject
char *str_join(char *buf, char *add)
{
    char *newbuf;
    int len;

    if (buf == 0)
        len = 0;
    else
        len = strlen(buf);
    newbuf = malloc(sizeof(*newbuf) * (len + strlen(add) + 1));
    if (newbuf == 0)
        return (0);
    newbuf[0] = 0;
    if (buf != 0)
        strcat(newbuf, buf);
    free(buf);
    strcat(newbuf, add);
    return (newbuf);
}

////////////////////////////////////////////////////////////////////////////////
// END IGNORE CODE
////////////////////////////////////////////////////////////////////////////////

// Step 2: General error function
void fatalError() {
    write(2, "Fatal error\n", 12);
    exit(1);
}

// Step 3: Send a message to everyone except the sender
void notifyOther(int author, char *str) {
    for (int fd = 0; fd <= max_fd; ++fd) {
        if (FD_ISSET(fd, &write_fds) && fd != author) {
            send(fd, str, strlen(str), MSG_NOSIGNAL);
        }
    }
}

// Step 4: Add a new client and announce their arrival
void registerClient(int fd) {
    if (fd > max_fd) {
        max_fd = fd;
    }
    // Note: this MUST be post-increment, don't fuck it up
    ids[fd] = count++;
    msgs[fd] = NULL;
    FD_SET(fd, &active_fds);
    sprintf(buf_write, "server: client %d just arrived\n", ids[fd]);
    notifyOther(fd, buf_write);
}

// Step 5: Announce a client has left, clean up, and remove them
void remove_client(int fd) {
    sprintf(buf_write, "server: client %d just left\n", ids[fd]);
    notifyOther(fd, buf_write);
    free(msgs[fd]);
    FD_CLR(fd, &active_fds);
    close(fd);
}

// Step 6: Extract each full line and broadcast it with the client id
void send_msg(int fd) {
    char *msg;

    int ret = extract_message(&msgs[fd], &msg);
    while (ret > 0) {
        sprintf(buf_write, "client %d: ", ids[fd]);
        notifyOther(fd, buf_write);
        notifyOther(fd, msg);
        free(msg);
        // Can be copy-pasted from 5 lines up
        ret = extract_message(&msgs[fd], &msg);
    }

    if (ret == -1) {
        fatalError();
    }
}

// Step 7: Bind to a socket
void bindShit(int sockfd, int port) {

    struct sockaddr_in servaddr;
    bzero(&servaddr, sizeof(servaddr));

    servaddr.sin_family = AF_INET;
    servaddr.sin_addr.s_addr = htonl(2130706433);
    servaddr.sin_port = htons(port);

    // comes with subject: delete printf/else/exit(0), call fatal_error() instead
    if (bind(sockfd, (const struct sockaddr *)&servaddr, sizeof(servaddr)) != 0) {
        fatalError();
    }

    if (listen(sockfd, 10) != 0) {
        fatalError();
    }
}

// Step 8: Fuck with the socket file descriptor
int doShit(int sockfd, int fd) {
    if (!FD_ISSET(fd, &read_fds)) {
        return 0;
    }

    if (fd == sockfd) {
        int client_fd = accept(sockfd, NULL, NULL);
        if (client_fd >= 0) {
            registerClient(client_fd);
            return 1;
        }
    }
    else {
        int bytes = recv(fd, buf_read, 1000, 0);
        if (bytes <= 0) {
            remove_client(fd);
            return 1;
        }
        buf_read[bytes] = '\0';
        msgs[fd] = str_join(msgs[fd], buf_read);
        if (!msgs[fd]) {
            fatalError();
        }
        send_msg(fd);
    }

    return 0;
}

// Step 9: Do this forever, the bulk of the program
void foreverLoop(int sockfd) {
    while (1) {
        read_fds = write_fds = active_fds;

        if (select(max_fd + 1, &read_fds, &write_fds, NULL, NULL) < 0) {
            fatalError();
        }

        for (int fd = 0; fd <= max_fd; fd++) {
            int shouldBreak = doShit(sockfd, fd);
            if (shouldBreak != 0) {
                break;
            }
        }
    }
}

// Step 10: Main function, set up and begin program loop
int main(int argc, char **argv) {
    if (argc != 2) {
        write(2, "Wrong number of arguments\n", 26);
        exit(1);
    }

    // comes with subject: delete printf/else/exit(0), call fatal_error() instead
    int sockfd = socket(AF_INET, SOCK_STREAM, 0);
    if (sockfd == -1) {
        fatalError();
    }

    int port = atoi(argv[1]);
    bindShit(sockfd, port);

    // write from here (delete the starter's accept/printf block after listen)
    FD_ZERO(&active_fds);
    FD_SET(sockfd, &active_fds);
    max_fd = sockfd;

    foreverLoop(sockfd);

    return 0;
}
