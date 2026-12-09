// comes with subject
#include <errno.h>
#include <string.h>
#include <unistd.h>
#include <stdlib.h>
#include <stdio.h>
#include <netdb.h>
#include <sys/socket.h>
#include <netinet/in.h>

int count = 0;
int max_fd = 0;
int ids[65536];
char *msgs[65536];

fd_set active_fds;
fd_set read_fds;
fd_set write_fds;
char buf_read[1001];
char buf_write[42];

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

void fatal_error() {
    write(2, "Fatal error\n", 12);
    exit(1);
}

void notify_other(int author, char *str) {
    for (int fd = 0; fd <= max_fd; fd++) {
        if (FD_ISSET(fd, &write_fds) && fd != author)
            send(fd, str, strlen(str), MSG_NOSIGNAL);
    }
}

void register_client(int fd) {
    if (fd > max_fd)
        max_fd = fd;
    ids[fd] = count++;
    msgs[fd] = NULL;
    FD_SET(fd, &active_fds);
    sprintf(buf_write, "server: client %d just arrived\n", ids[fd]);
    notify_other(fd, buf_write);
}

void remove_client(int fd) {
    sprintf(buf_write, "server: client %d just left\n", ids[fd]);
    notify_other(fd, buf_write);
    free(msgs[fd]);
    FD_CLR(fd, &active_fds);
    close(fd);
}

void send_msg(int fd) {
    char *msg;
    int ret;

    while ((ret = extract_message(&msgs[fd], &msg)) > 0) {
        sprintf(buf_write, "client %d: ", ids[fd]);
        notify_other(fd, buf_write);
        notify_other(fd, msg);
        free(msg);
    }
    if (ret == -1)
        fatal_error();
}

// write: add (int argc, char **argv) + argc check; delete connfd, len, cli
int main(int argc, char **argv) {
    if (argc != 2) {
        write(2, "Wrong number of arguments\n", 26);
        exit(1);
    }

    // comes with subject: delete printf/else/exit(0), call fatal_error() instead
    int sockfd = socket(AF_INET, SOCK_STREAM, 0);
    if (sockfd == -1)
        fatal_error();

    // comes with subject: keep verbatim, only change 8081 -> atoi(argv[1])
    struct sockaddr_in servaddr;
    bzero(&servaddr, sizeof(servaddr));

    servaddr.sin_family = AF_INET;
    servaddr.sin_addr.s_addr = htonl(2130706433);
    servaddr.sin_port = htons(atoi(argv[1]));

    // comes with subject: delete printf/else/exit(0), call fatal_error() instead
    if (bind(sockfd, (const struct sockaddr *)&servaddr, sizeof(servaddr)) != 0)
        fatal_error();
    if (listen(sockfd, 10) != 0)
        fatal_error();

    // write from here (delete the starter's accept/printf block after listen)
    FD_ZERO(&active_fds);
    FD_SET(sockfd, &active_fds);
    max_fd = sockfd;

    while (1) {
        read_fds = write_fds = active_fds;

        if (select(max_fd + 1, &read_fds, &write_fds, NULL, NULL) < 0)
            fatal_error();

        for (int fd = 0; fd <= max_fd; fd++) {
            if (!FD_ISSET(fd, &read_fds))
                continue;

            if (fd == sockfd) {
                int client_fd = accept(sockfd, NULL, NULL);
                if (client_fd >= 0) {
                    register_client(client_fd);
                    break;
                }
            }
            else {
                int bytes = recv(fd, buf_read, 1000, 0);
                if (bytes <= 0) {
                    remove_client(fd);
                    break;
                }
                buf_read[bytes] = '\0';
                msgs[fd] = str_join(msgs[fd], buf_read);
                if (!msgs[fd])
                    fatal_error();
                send_msg(fd);
            }
        }
    }
    return 0;
}
