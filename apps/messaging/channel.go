package main

import (
	"context"
	"errors"
)

// letter is one message to one recipient, as a channel sends it.
type letter struct {
	ID      string    `json:"-"`
	To      recipient `json:"to"`
	Sender  sender    `json:"sender"`
	Content content   `json:"content"`
}

type recipient struct {
	Address string   `json:"address"`
	Name    string   `json:"name,omitempty"`
	CC      []string `json:"cc,omitempty"`
	BCC     []string `json:"bcc,omitempty"`
}

type sender struct {
	Name    string `json:"name,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
}

type content struct {
	Title string `json:"title,omitempty"`
	Body  string `json:"body"`
}

// channel is a way to reach a person. Another provider is another of these.
type channel interface {
	// check normalises a recipient's address, or says why it is not one.
	check(r recipient) (recipient, error)
	// send makes one attempt. errRecipient and errMessage are final; any
	// other error is tried again.
	send(ctx context.Context, l letter) error
}

var (
	// errRecipient is a provider that says this address cannot be reached.
	errRecipient = errors.New("the recipient was refused")
	// errMessage is a provider that will not take this message at all.
	errMessage = errors.New("the message was refused")
)
